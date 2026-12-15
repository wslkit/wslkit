package host

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wslkit/wslkit/internal/agent/config"
)

// A preset enabled while the daemon runs is served without a restart.
func TestConfigReloadsWhenTheFileChanges(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host.json")
	if err := config.Save(path, config.Host{Port: config.DefaultPort, Allow: []string{`npipe:\\.\pipe\a`}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadHost(path)
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{Config: cfg, ConfigFile: path, Logger: log.New(io.Discard, "", 0)}
	if !d.config().Allowed(`npipe:\\.\pipe\a`) || d.config().Allowed("toast:wslkit") {
		t.Fatal("initial allow list")
	}
	if err := config.Save(path, config.Host{Port: config.DefaultPort, Allow: []string{`npipe:\\.\pipe\a`, "toast:wslkit"}}); err != nil {
		t.Fatal(err)
	}
	// File systems with coarse timestamps: make the change visible.
	later := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if !d.config().Allowed("toast:wslkit") {
		t.Fatal("the new target was not picked up")
	}
	// A broken file keeps what was there.
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	evenLater := later.Add(2 * time.Second)
	_ = os.Chtimes(path, evenLater, evenLater)
	if !d.config().Allowed("toast:wslkit") {
		t.Fatal("a broken file replaced a working allow list")
	}
}
