package render

import (
	"strings"
	"testing"
	"time"

	"github.com/wslkit/wslkit/internal/env"
)

// #132: the report carries the end of WSL's install log and names a failed
// install's MSI log, with the user's name scrubbed, short form included.
func TestReportInstallLog(t *testing.T) {
	e := env.New("t")
	e.UserProfile = `C:\Users\jane.doe`
	e.Runtime.InstallLog = env.Ok(env.InstallLog{
		Path: `C:\Windows\Temp\wsl-install-log.txt`,
		Tail: []string{
			`2026-12-12T15:53:03Z C:\Program Files\WSL\wsl.exe[3.0.5.0]: Upgrading via MSI package: C:\Users\JANEDO~1\AppData\Local\Temp\wsl.3.1.0.0.x64.msi`,
			`2026-12-12T15:54:23Z C:\Windows\System32\MsiExec.exe[3.1.0.0]: MSI install: WslFinalizeInstallation`,
		},
		MSILogs: []env.LogFile{{Path: `C:\Users\jane.doe\AppData\Local\Temp\wsl-install-logs.txt`, Size: 4096, Modified: time.Date(2026, 12, 12, 15, 54, 0, 0, time.UTC)}},
	}, "t")
	var b strings.Builder
	Report(&b, e, nil, Options{Version: "test"})
	out := b.String()
	for _, want := range []string{"WSL install log, last 2 lines", "WslFinalizeInstallation", "left an MSI log", "wsl-install-logs.txt (4 KB"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	for _, leak := range []string{"jane", "JANEDO"} {
		if strings.Contains(out, leak) {
			t.Errorf("%q leaked:\n%s", leak, out)
		}
	}

	e.Runtime.InstallLog = env.Absent[env.InstallLog]("t")
	b.Reset()
	Report(&b, e, nil, Options{Version: "test"})
	if strings.Contains(b.String(), "install log") {
		t.Errorf("no log, no section:\n%s", b.String())
	}
}
