package perf

import (
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/env"
	"github.com/wslkit/wslkit/internal/probe"
)

func memEnv(wslconfig string, ws uint64) *env.Env {
	e := env.New("t")
	e.Host.TotalMemoryBytes = env.Ok(uint64(32*gib), "t")
	e.Config.WslConfig = env.Ok(wslconfig, "t")
	e.Procs.VmmemName = "vmmemWSL"
	e.Procs.VmmemWorkingSet = env.Ok(ws, "t")
	return e
}

// #143: a negative idle timeout keeps the VM, and vmmem, up on purpose; MEM001
// says so rather than leaving the user to guess.
func TestMemoryKeptRunning(t *testing.T) {
	for _, tc := range []struct {
		name, cfg, want string
	}{
		{"Settings toggle", "[general]\ninstanceIdleTimeout=-1\n", "Keep WSL running"},
		{"VM timeout", "[wsl2]\nvmIdleTimeout=-1\n", "vmIdleTimeout=-1: the VM is never shut down"},
	} {
		r := (Memory{}).Run(memEnv(tc.cfg, 2*gib))
		if r.Status != probe.OK || !strings.Contains(r.Detail, tc.want) {
			t.Errorf("%s: %s, detail %q", tc.name, r.Status, r.Detail)
		}
	}
	r := (Memory{}).Run(memEnv("[general]\ninstanceIdleTimeout=-1\n", 15*gib))
	if r.Status != probe.Warn || !strings.Contains(r.Detail, "never idles") {
		t.Errorf("near the cap: %s, detail %q", r.Status, r.Detail)
	}
	for _, cfg := range []string{"", "[general]\ninstanceIdleTimeout=15000\n", "[general]\ninstanceIdleTimeout=oops\n"} {
		if r := (Memory{}).Run(memEnv(cfg, 15*gib)); strings.Contains(r.Detail, "never") {
			t.Errorf("%q: %q", cfg, r.Detail)
		}
	}
}
