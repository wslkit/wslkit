//go:build windows

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/wslkit/wslkit/internal/disk"
	"github.com/wslkit/wslkit/internal/redact"
	"github.com/wslkit/wslkit/internal/wsltrace"
)

func (a *App) logUsage() {
	fmt.Fprint(a.Stderr, `wslkit log: what WSL itself recorded.

  wslkit log trace [flags] [-- command ...]
                                       record WSL's own trace events while a
                                       command runs, then show what they say

trace flags:
  -d NAME          start this distribution (default: the default one)
  --all            every event, not only the ones a diagnosis reads
  --json           machine-readable output on stdout
  --keep FILE      also save the raw trace (.etl), unredacted
  --no-redact      leave user names and profile paths in the output

With no command it starts the distribution and runs /bin/true in it, which
is the start that fails when WSL will not start. Give a command after -- to
trace something else: wslkit log trace -- wsl.exe --mount D:\disk.vhdx --vhd

WSL records where it failed, by source file, line and HRESULT, which settings
it gave the VM, and the guest's kernel log, in trace events nothing keeps: a
trace exists only if it was running when the failure happened. So this one
runs around the command. Starting it needs an elevated console, or an account
in the Performance Log Users group; it never asks for elevation itself.
`)
}

func (a *App) log(args []string) int {
	if len(args) == 0 {
		a.logUsage()
		return ExitUsage
	}
	switch args[0] {
	case "trace":
		return a.logTrace(args[1:])
	case "help", "--help", "-h":
		a.logUsage()
		return ExitOK
	default:
		fmt.Fprintf(a.Stderr, "unknown log subcommand %q\n\n", args[0])
		a.logUsage()
		return ExitUsage
	}
}

// errTraceDenied means Windows refused to start the session: the console
// is not elevated and the account is not in Performance Log Users.
var errTraceDenied = errors.New("starting a trace session needs an elevated console, or an account in the Performance Log Users group")

func (a *App) logTrace(args []string) int {
	fs := flag.NewFlagSet("log trace", flag.ContinueOnError)
	fs.SetOutput(a.Stderr)
	distro := fs.String("d", "", "start this distribution")
	all := fs.Bool("all", false, "every event, not only the ones a diagnosis reads")
	jsonOut := fs.Bool("json", false, "machine-readable output on stdout")
	keep := fs.String("keep", "", "also save the raw trace (.etl) here")
	noRedact := fs.Bool("no-redact", false, "leave user names and profile paths in")
	if err := fs.Parse(args); err != nil {
		return ExitUsage
	}
	command := fs.Args()
	if len(command) == 0 {
		command = []string{"wsl.exe"}
		if *distro != "" {
			command = append(command, "-d", *distro)
		}
		command = append(command, "--exec", "/bin/true")
	} else if *distro != "" {
		fmt.Fprintln(a.Stderr, "error: -d starts a distribution; with a command of your own, put it in the command")
		return ExitUsage
	}

	dir, err := os.MkdirTemp("", "wslkit-trace-")
	if err != nil {
		fmt.Fprintf(a.Stderr, "error: %v\n", err)
		return ExitCollector
	}
	defer func() { _ = os.RemoveAll(dir) }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	t := traceSession{name: fmt.Sprintf("wslkit-trace-%d", os.Getpid()), dir: dir}
	if err := t.start(); err != nil {
		fmt.Fprintf(a.Stderr, "error: %v\n", err)
		if errors.Is(err, errTraceDenied) {
			return ExitUsage
		}
		return ExitCollector
	}
	if !*jsonOut {
		fmt.Fprintf(a.Stderr, "tracing: %s\n", strings.Join(command, " "))
	}

	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	// The command's own output is the failure the trace explains; it goes
	// to stderr so stdout stays the report.
	cmd.Stdout, cmd.Stderr = a.Stderr, a.Stderr
	runErr := cmd.Run()
	exit := 0
	if runErr != nil {
		var ee *exec.ExitError
		if errors.As(runErr, &ee) {
			exit = ee.ExitCode()
		} else {
			exit = -1
			fmt.Fprintf(a.Stderr, "error: running %s: %v\n", command[0], runErr)
		}
	}
	// The service writes its last events as the command returns; give the
	// session a moment before it stops.
	time.Sleep(time.Second)

	events, stopErr := t.stopAndDecode()
	if stopErr != nil {
		fmt.Fprintf(a.Stderr, "error: %v\n", stopErr)
		return ExitCollector
	}
	if *keep != "" {
		if err := copyFile(t.etl(), *keep); err != nil {
			fmt.Fprintf(a.Stderr, "error: keeping the trace: %v\n", err)
		} else if !*jsonOut {
			fmt.Fprintf(a.Stderr, "raw trace, unredacted: %s\n", *keep)
		}
	}

	rules := redact.Rules{}
	if !*noRedact {
		if home, err := os.UserHomeDir(); err == nil {
			rules.UserProfile = home
		}
		if h, err := os.Hostname(); err == nil {
			rules.Hostname = h
		}
	}
	if *jsonOut {
		o := wsltrace.JSON(events, *all, rules)
		o["command"] = redact.String(strings.Join(command, " "), rules)
		o["exit_code"] = exit
		if err := disk.WriteJSONLine(a.Stdout, o); err != nil {
			fmt.Fprintf(a.Stderr, "error: %v\n", err)
			return ExitCollector
		}
	} else {
		fmt.Fprintf(a.Stdout, "\nthe command exited %d; WSL recorded:\n\n", exit)
		wsltrace.Render(a.Stdout, events, *all, rules)
	}
	if exit != 0 {
		return ExitFindings
	}
	return ExitOK
}

// traceSession is one real-time ETW session, driven with logman and decoded
// with tracerpt: both ship with Windows, and tracerpt reads TraceLogging's
// self-describing events without a manifest.
type traceSession struct {
	name string
	dir  string
}

func (t traceSession) etl() string { return filepath.Join(t.dir, "wsl.etl") }

func (t traceSession) start() error {
	pf := filepath.Join(t.dir, "providers.txt")
	if err := os.WriteFile(pf, []byte(wsltrace.ProviderFile()), 0o600); err != nil {
		return err
	}
	out, err := sysTool("logman", "start", t.name, "-pf", pf, "-ets", "-o", t.etl())
	if err != nil {
		// logman exits 0x80070005 and says so in the user's language;
		// the code is what can be relied on.
		var ee *exec.ExitError
		if errors.As(err, &ee) && uint32(ee.ExitCode()) == 0x80070005 || strings.Contains(out, "Access is denied") {
			return errTraceDenied
		}
		return fmt.Errorf("logman could not start the trace session: %v: %s", err, strings.TrimSpace(out))
	}
	return nil
}

func (t traceSession) stopAndDecode() ([]wsltrace.Event, error) {
	if out, err := sysTool("logman", "stop", t.name, "-ets"); err != nil {
		return nil, fmt.Errorf("logman could not stop the trace session %s: %v: %s", t.name, err, strings.TrimSpace(out))
	}
	xmlPath := filepath.Join(t.dir, "wsl.xml")
	if out, err := sysTool("tracerpt", t.etl(), "-o", xmlPath, "-of", "XML", "-y"); err != nil {
		return nil, fmt.Errorf("tracerpt could not decode the trace: %v: %s", err, strings.TrimSpace(out))
	}
	f, err := os.Open(xmlPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return wsltrace.Parse(f)
}

// sysTool runs a tool from System32 by its full path, so a logman.exe
// somewhere earlier on PATH is never the one that runs.
func sysTool(name string, args ...string) (string, error) {
	exe := filepath.Join(os.Getenv("SystemRoot"), "System32", name+".exe")
	out, err := exec.Command(exe, args...).CombinedOutput()
	return string(out), err
}

func copyFile(from, to string) error {
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o600)
}
