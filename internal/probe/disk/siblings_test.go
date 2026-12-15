package disk

import (
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/env"
	"github.com/wslkit/wslkit/internal/probe"
)

func siblingsEnv(runtime string, version int, siblings ...string) *env.Env {
	e := env.New("t")
	if runtime != "" {
		e.Runtime.Version = env.Ok(runtime, "t")
	}
	e.Distros = env.Ok([]env.Distro{{Name: "alpine", Version: version, Vhd: env.Ok(env.VhdInfo{Path: `D:\WSL\alpine\ext4.vhdx`, UnregisterSiblings: siblings}, "t")}}, "t")
	return e
}

// Measured on WSL 3.0.5 (#146): an in-place import into a folder holding
// rootfs\ and temp\ lost both on unregister (microsoft/WSL#42208).
func TestUnregisterSiblings(t *testing.T) {
	if r := (UnregisterSiblings{}).Run(siblingsEnv("3.0.5.0", 2)); r.Status != probe.OK {
		t.Fatalf("none -> %s %q", r.Status, r.Summary)
	}
	r := (UnregisterSiblings{}).Run(siblingsEnv("3.0.5.0", 2, "rootfs", "temp"))
	if r.Status != probe.Warn || !strings.Contains(r.Detail, `D:\WSL\alpine\rootfs\ and D:\WSL\alpine\temp\`) || !strings.Contains(r.FixHint, "disk trash") || len(r.Refs) == 0 {
		t.Fatalf("3.0.5 -> %s %q %q", r.Status, r.Summary, r.Detail)
	}
	if r := (UnregisterSiblings{}).Run(siblingsEnv("", 2, "temp")); r.Status != probe.Warn || !strings.Contains(r.Detail, "this WSL") {
		t.Fatalf("unknown runtime -> %s %q", r.Status, r.Detail)
	}
	if r := (UnregisterSiblings{}).Run(siblingsEnv("3.1.0.0", 2, "rootfs")); r.Status != probe.OK || !strings.Contains(r.Summary, "3.1.0") {
		t.Fatalf("3.1.0 -> %s %q", r.Status, r.Summary)
	}
	// A WSL 1 distribution's rootfs\ is the distribution itself.
	if r := (UnregisterSiblings{}).Run(siblingsEnv("3.0.5.0", 1, "rootfs", "temp")); r.Status != probe.OK {
		t.Fatalf("WSL 1 -> %s %q", r.Status, r.Summary)
	}
}
