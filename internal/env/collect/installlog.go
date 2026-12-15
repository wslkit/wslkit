package collect

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wslkit/wslkit/internal/env"
)

// installLogTail is how many lines of WSL's install log a report carries: the
// last install or update is about a dozen steps.
const installLogTail = 20

// installLogMaxRead bounds how much of the log is read: it only ever grows.
const installLogMaxRead = 64 << 10

// readInstallLog reads WSL's install logs: the high-level one in the system
// temp folder, and the verbose MSI logs WSL keeps in the user's temp folder
// after a failed install, update or uninstall (install.cpp).
func readInstallLog(systemTemp, userTemp string) env.Field[env.InstallLog] {
	path := filepath.Join(systemTemp, "wsl-install-log.txt")
	const src = "wsl-install-log.txt"
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return env.Absent[env.InstallLog](src)
		}
		return env.Fail[env.InstallLog](fileErrKind(err), src, err)
	}
	defer f.Close()
	midFile := false
	if st, err := f.Stat(); err == nil && st.Size() > installLogMaxRead {
		if _, err := f.Seek(st.Size()-installLogMaxRead, io.SeekStart); err != nil {
			return env.Fail[env.InstallLog](fileErrKind(err), src, err)
		}
		midFile = true
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return env.Fail[env.InstallLog](fileErrKind(err), src, err)
	}
	log := env.InstallLog{Path: path, Tail: tailLines(b, installLogTail, midFile)}
	for _, name := range []string{"wsl-install-logs.txt", "wsl-uninstall-logs.txt"} {
		p := filepath.Join(userTemp, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			log.MSILogs = append(log.MSILogs, env.LogFile{Path: p, Size: st.Size(), Modified: st.ModTime().UTC()})
		}
	}
	return env.Ok(log, src)
}

// tailLines returns the last n non-empty lines of b. When b starts mid-file,
// its first line is partial and dropped.
func tailLines(b []byte, n int, midFile bool) []string {
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimRight(l, "\r"); strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if midFile && len(lines) > 0 {
		lines = lines[1:]
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return lines
}

// fileErrKind is kindOf for plain file errors, without the Windows-only cases.
func fileErrKind(err error) env.ErrKind {
	if os.IsPermission(err) {
		return env.ErrNeedsElevation
	}
	return env.ErrOther
}
