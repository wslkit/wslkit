package collect

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #132: the end of WSL's install log, and the MSI logs a failed run leaves.
func TestReadInstallLog(t *testing.T) {
	sys, user := t.TempDir(), t.TempDir()
	if f := readInstallLog(sys, user); !f.Absent() {
		t.Fatalf("no log should be absent: %+v", f)
	}

	var b strings.Builder
	b.WriteString("\xef\xbb\xbf")
	for i := 1; i <= 30; i++ {
		fmt.Fprintf(&b, "2026-12-12T15:53:%02d.0Z C:\\Windows\\System32\\MsiExec.exe[3.1.0.0]: MSI install: step %d\r\n", i, i)
	}
	if err := os.WriteFile(filepath.Join(sys, "wsl-install-log.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	f := readInstallLog(sys, user)
	if !f.OK() || len(f.Value.Tail) != installLogTail || !strings.HasSuffix(f.Value.Tail[installLogTail-1], "step 30") || len(f.Value.MSILogs) != 0 {
		t.Fatalf("tail: %+v", f)
	}

	if err := os.WriteFile(filepath.Join(user, "wsl-install-logs.txt"), []byte("MSI (s) ..."), 0o644); err != nil {
		t.Fatal(err)
	}
	if f := readInstallLog(sys, user); len(f.Value.MSILogs) != 1 || f.Value.MSILogs[0].Size == 0 {
		t.Fatalf("MSI logs: %+v", f.Value.MSILogs)
	}
}

// A log larger than the read limit is read from its end, and the first line
// of that read is a fragment.
func TestReadInstallLogLargeFile(t *testing.T) {
	sys := t.TempDir()
	big := strings.Repeat("a fragment of an old line\n", installLogMaxRead/10) + "2026-12-12T15:54:23Z last step\n"
	if err := os.WriteFile(filepath.Join(sys, "wsl-install-log.txt"), []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	f := readInstallLog(sys, t.TempDir())
	tail := f.Value.Tail
	if !f.OK() || len(tail) != installLogTail || tail[len(tail)-1] != "2026-12-12T15:54:23Z last step" {
		t.Fatalf("tail: %q", tail)
	}
	if got := tailLines([]byte("tial line\nwhole line\n"), 5, true); len(got) != 1 || got[0] != "whole line" {
		t.Fatalf("a mid-file read keeps its partial first line: %q", got)
	}
}
