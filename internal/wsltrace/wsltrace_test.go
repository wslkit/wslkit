package wsltrace

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/redact"
)

// Captured on WSL 3.1.0 with logman and these providers, decoded with
// tracerpt -of XML, GuestTelemetry dropped and the profile name replaced:
// a distribution whose rootfs is only /etc/os-release, and Ubuntu with
// .wslconfig pointing kernel= at a file that does not exist.
func load(t *testing.T, name string) []Event {
	t.Helper()
	f, err := os.Open("testdata/wsl-3.1.0-" + name + ".xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	ev, err := Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func find(events []Event, name string) (Event, bool) {
	for _, e := range events {
		if e.Name == name {
			return e, true
		}
	}
	return Event{}, false
}

func TestParseKeepsOnlyWSLProviders(t *testing.T) {
	ev := load(t, "missing-kernel")
	if len(ev) == 0 {
		t.Fatal("no events")
	}
	for _, e := range ev {
		if !strings.HasPrefix(e.Provider, "Microsoft.Windows.") {
			t.Errorf("event from %q", e.Provider)
		}
		if e.Time.IsZero() {
			t.Errorf("%s has no time", e.Name)
		}
		if e.Get("PartA_PrivTags") != "" {
			t.Errorf("%s keeps telemetry plumbing", e.Name)
		}
	}
}

// The VM failure: the service names the file and line, and the HRESULT
// behind the message the console prints.
func TestMissingKernel(t *testing.T) {
	ev := load(t, "missing-kernel")
	e, ok := find(ev, "Error")
	if !ok || !strings.HasSuffix(e.Get("file"), "WslCoreVm.cpp") || strings.TrimSpace(e.Get("linenumber")) != "219" || e.Get("hr") != "0x80040307" {
		t.Fatalf("Error event: %+v", e)
	}
	end, ok := find(ev, "CreateInstanceEnd")
	if !ok || end.Get("success") != "0" || end.Get("errorContext") != "2304" {
		t.Fatalf("CreateInstanceEnd: %+v", end)
	}
	if u, _ := find(ev, "UserVisibleError"); u.Get("ErrorCode") != "Wsl/Service/CreateInstance/CreateVm/WSL_E_CUSTOM_KERNEL_NOT_FOUND" {
		t.Fatalf("UserVisibleError: %+v", u)
	}
	s := Settings(ev)
	has := map[string]string{}
	for _, f := range s {
		has[f.Name] = f.Value
	}
	if has["EnableDnsTunneling"] != "1" || has["EnableAutoProxy"] != "1" || has["vmId"] != "" {
		t.Errorf("settings %v", s)
	}

	var b bytes.Buffer
	Render(&b, ev, false, redact.Rules{})
	out := b.String()
	for _, want := range []string{
		"src/windows/service/exe/WslCoreVm.cpp:219 hr=0x80040307 The custom kernel",
		"success=0 error=-2147220729 errorContext=2304",
		"ErrorCode=Wsl/Service/CreateInstance/CreateVm/WSL_E_CUSTOM_KERNEL_NOT_FOUND",
		"the VM was given:",
		"EnableDnsTunneling=1",
		`C:\Users\<user>\.wslconfig`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"__w", "GetProxySettings", "PartA"} {
		if strings.Contains(out, not) {
			t.Errorf("render shows %q:\n%s", not, out)
		}
	}
}

// The guest failure: the instance was created, and the guest kernel log
// says what init could not do, which the console does not.
func TestDistroStartFails(t *testing.T) {
	ev := load(t, "distro-start-fails")
	var b bytes.Buffer
	Render(&b, ev, false, redact.Rules{})
	out := b.String()
	for _, want := range []string{
		"execv(/bin/mount) failed with 2",
		"Processing /etc/fstab with mount -a failed.",
		"distroName=wslkit-t93 success=1",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "SecCompDispatcher") {
		t.Error("seccomp telemetry is noise")
	}
}

func TestJSONIsRedacted(t *testing.T) {
	ev := load(t, "missing-kernel")
	o := JSON(ev, false, redact.Rules{})
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(o); err != nil {
		t.Fatal(err)
	}
	s := buf.String()
	if !strings.Contains(s, `C:\\Users\\<user>`) || !strings.Contains(s, `"settings"`) || !strings.Contains(s, `"Error"`) {
		t.Errorf("json: %s", s)
	}
	if empty := JSON(nil, false, redact.Rules{}); empty["events"] == nil {
		t.Error("no events must still be a list")
	}
}

func TestRenderSaysWhenNothingWasRecorded(t *testing.T) {
	var b bytes.Buffer
	Render(&b, nil, false, redact.Rules{})
	if !strings.Contains(b.String(), "recorded nothing") {
		t.Error(b.String())
	}
}

func TestProviderFile(t *testing.T) {
	f := ProviderFile()
	if !strings.Contains(f, "{b99cdb5a-039c-5046-e672-1a0de0a40211} 0xffffffffffffffff 0xff\r\n") || strings.Count(f, "\r\n") != len(Providers) {
		t.Errorf("provider file:\n%s", f)
	}
}

// A cold start writes the whole kernel boot into the guest log; only WSL's
// own errors, failed units and the kernel giving up are worth a line.
func TestGuestLogFilter(t *testing.T) {
	for text, want := range map[string]bool{
		"[ 7.05] WSL (2 - init(x)) ERROR: UtilCreateProcessAndWait:731: execv(/bin/mount) failed with 2": true,
		"[FAILED] Failed to start wsl-pro.service":                                                       true,
		"[ 1.0] Kernel panic - not syncing: VFS":                                                         true,
		"[ 0.25] brd: module loaded":                                                                     false,
		"[ 2.44] misc dxg: dxgk: dxgkio_query_adapter_info: Ioctl failed: -22":                           false,
		"CheckConnection: v4 result (1), error (0)":                                                      false,
	} {
		e := Event{Name: "GuestLog", Fields: []Field{{"text", text}}}
		if got := Diagnostic(e); got != want {
			t.Errorf("%q: %v, want %v", text, got, want)
		}
	}
}

// wsl.exe records the same exception on every start that works.
func TestBenignExceptionIsHidden(t *testing.T) {
	e := Event{Name: "LxssException", Fields: []Field{{"File", "C:/__w/1/s/src/windows/common/HandleIO.cpp"}, {"HRESULT", "0x80070006"}}}
	if Diagnostic(e) {
		t.Error("the relay's closing exception is noise")
	}
	e.Fields[1].Value = "0x80040307"
	if !Diagnostic(e) {
		t.Error("another HRESULT from the same file is not")
	}
}

// The settings print only for a start that failed.
func TestSettingsOnlyWhenTheStartFailed(t *testing.T) {
	var b bytes.Buffer
	Render(&b, load(t, "distro-start-fails"), false, redact.Rules{})
	if strings.Contains(b.String(), "the VM was given") {
		t.Errorf("settings for a start the service considered a success:\n%s", b.String())
	}
	if !Failed(load(t, "missing-kernel")) || Failed(load(t, "distro-start-fails")) {
		t.Error("Failed")
	}
}

// systemd's "…" in the guest log arrives from tracerpt as UTF-8 read as
// Windows-1252.
func TestFixMojibake(t *testing.T) {
	for in, want := range map[string]string{
		"proc-sysâ€¦rmats":         "proc-sys…rmats",
		"plain ascii":              "plain ascii",
		"café already":             "café already",
		"C:\\Users\\u\\.wslconfig": "C:\\Users\\u\\.wslconfig",
	} {
		if got := fixMojibake(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
