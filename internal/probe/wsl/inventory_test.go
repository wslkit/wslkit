package wsl

import (
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/env"
	"github.com/wslkit/wslkit/internal/probe"
)

func inventoryEnv(runtime string, names ...string) *env.Env {
	e := env.New("t")
	e.Runtime.Version = env.Ok(runtime, "t")
	var ds []env.Distro
	for i, n := range names {
		ds = append(ds, env.Distro{GUID: "{g" + string(rune('0'+i)) + "}", Name: n, Version: 2, State: 1, DefaultUid: 1000})
	}
	e.Distros = env.Ok(ds, "t")
	return e
}

// #147: a name over LX_INIT_DISTRO_NAME_MAX crashed the WSL service on every
// listing before 3.1.0 (microsoft/WSL#42141); 3.1.0 skips it.
func TestInventoryOverlongName(t *testing.T) {
	long := strings.Repeat("a", distroNameMax+1)

	r := (Inventory{}).Run(inventoryEnv("3.0.5.0", "Ubuntu", long))
	if r.Status != probe.Fail || !strings.Contains(r.Detail, `Lxss\{g1}`) || !strings.Contains(r.Detail, "crashes") {
		t.Fatalf("3.0.5: %s %q\n%s", r.Status, r.Summary, r.Detail)
	}
	r = (Inventory{}).Run(inventoryEnv("3.1.0.0", "Ubuntu", long))
	if r.Status != probe.Warn || !strings.Contains(r.Detail, "skips it") {
		t.Fatalf("3.1.0: %s %q\n%s", r.Status, r.Summary, r.Detail)
	}
	// The limit counts UTF-16 units, not bytes: 256 accented letters are
	// 512 bytes of UTF-8 but 256 units, which is fine.
	if r := (Inventory{}).Run(inventoryEnv("3.0.5.0", strings.Repeat("é", distroNameMax))); r.Status != probe.OK {
		t.Fatalf("256 units: %s %q", r.Status, r.Summary)
	}
	// Characters outside the BMP take two units each.
	if r := (Inventory{}).Run(inventoryEnv("3.0.5.0", strings.Repeat("😀", distroNameMax/2+1))); r.Status != probe.Fail {
		t.Fatalf("surrogate pairs: %s %q", r.Status, r.Summary)
	}
}
