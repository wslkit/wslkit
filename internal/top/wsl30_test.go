package top

import (
	"context"
	"os"
	"strings"
	"testing"
)

// Captured with `wslkit top --raw` on WSL 3.0.1, the first stable release with
// a cgroup namespace per distribution (microsoft/WSL#41512, from 2.9.13).
// Inside one, /proc/self/cgroup says /non-systemd and /sys/fs/cgroup is the
// distribution's own cgroup. Ubuntu runs systemd; skrog-engine does not;
// Alpine 3.24 has only busybox, whose nsenter has no -C, so its node in the
// VM's tree cannot be named and reads as /.
func wsl30(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/wsl-3.0.1-" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWSL30TakesTheCgroupMethod(t *testing.T) {
	for name, path := range map[string]string{
		"systemd":    "/wsl-user/distro-22439",
		"no-systemd": "/wsl-user/distro-141",
		"busybox":    "/",
	} {
		s, _, err := ParseSample(name, wsl30(t, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.Method != MethodCgroup || s.CgroupPath != path {
			t.Errorf("%s: method %q, path %q", name, s.Method, s.CgroupPath)
		}
		if s.MemoryBytes == 0 || s.AnonBytes == nil || s.PIDs == nil || s.Pressure == nil || s.ReadBytes == nil {
			t.Errorf("%s: a cgroup counter is missing: %+v", name, s)
		}
	}
}

// Inside the namespace, /sys/fs/cgroup/*/ are the distribution's own children
// (Ubuntu's system.slice and init.scope), already counted in its row. Reported
// as VM-root groups they would count its memory twice, the same leak the 2.7
// guard exists for.
func TestWSL30ReportsNoGroups(t *testing.T) {
	for _, name := range []string{"systemd", "no-systemd", "busybox"} {
		out := wsl30(t, name)
		if strings.Contains(out, "\ng.") {
			t.Errorf("%s: the script printed group lines inside a cgroup namespace", name)
		}
		if g := ParseGroups(out); len(g) != 0 {
			t.Errorf("%s: groups %+v", name, g)
		}
	}
}

// The fixtures prove the parsing; these prove the script that produced them.
// The script that shipped before WSL 3.0 looked only for /wsl-user/distro-N in
// /proc/self/cgroup, found /non-systemd, and fell back to summing /proc.
func TestDistroScriptFindsANamespacedCgroup(t *testing.T) {
	if !strings.Contains(SampleScript, "[ -r /sys/fs/cgroup/memory.current ]") {
		t.Error("the script must recognise a namespace root by its memory.current")
	}
	if !strings.Contains(SampleScript, `[ "$namespaced" = no ]`) {
		t.Error("the group rows must be gated on not being in a namespace")
	}
}

// Captured with `wslkit top --raw` on WSL 3.1.0 (pre-release, 2026-12-11):
// Ubuntu with systemd, and skrog-engine without. 3.1.0 keeps 3.0's layout:
// each distribution is in its own cgroup namespace and the script reads it as
// /wsl-user/distro-N (#148). The script of the time printed no group rows
// there; TestWSL31ReadsTheVMRootFromOutside has the one that does.
//
// busybox is an Alpine 3.25.1 minirootfs, captured after #109 with the script
// that reads the VM's root: BusyBox 1.38's nsenter still has no -C, so the
// node reads as / and the distribution reports no group rows at all.
func TestWSL31KeepsTheNamespacedLayout(t *testing.T) {
	for name, path := range map[string]string{
		"systemd":    "/wsl-user/distro-674",
		"no-systemd": "/wsl-user/distro-2160",
		"busybox":    "/",
	} {
		b, err := os.ReadFile("testdata/wsl-3.1.0-" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		out := string(b)
		s, _, err := ParseSample(name, out)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.Method != MethodCgroup || s.CgroupPath != path {
			t.Errorf("%s: method %q, path %q", name, s.Method, s.CgroupPath)
		}
		if s.MemoryBytes == 0 || s.AnonBytes == nil || s.PIDs == nil || s.Pressure == nil || s.ReadBytes == nil {
			t.Errorf("%s: a cgroup counter is missing: %+v", name, s)
		}
		if g := ParseGroups(out); len(g) != 0 {
			t.Errorf("%s: groups %+v", name, g)
		}
	}
}

// Captured with `wslkit top --raw` on WSL 3.1.0 after #109: the script reads
// the VM's root through a cgroup2 mount made from WSL's init's namespace, in a
// mount namespace of its own. Ubuntu runs systemd; the other is a throwaway
// ubuntu-base distribution without it, with a cgroup made at the VM's root
// for the capture and removed after it.
func TestWSL31ReadsTheVMRootFromOutside(t *testing.T) {
	type row struct {
		kind Kind
		path string
	}
	for name, want := range map[string][]row{
		"systemd-vm-root": {{KindWSL, "/wsl-user/internal"}},
		"vm-root":         {{KindWSL, "/wsl-user/internal"}, {KindCgroup, "/wslkit-t109"}},
	} {
		b, err := os.ReadFile("testdata/wsl-3.1.0-" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		out := string(b)
		s, _, err := ParseSample(name, out)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if s.Method != MethodCgroup || !strings.HasPrefix(s.CgroupPath, "/wsl-user/distro-") {
			t.Errorf("%s: method %q, path %q", name, s.Method, s.CgroupPath)
		}
		groups := ParseGroups(out)
		if len(groups) != len(want) {
			t.Fatalf("%s: groups %+v", name, groups)
		}
		for i, g := range groups {
			if g.Kind != want[i].kind || g.CgroupPath != want[i].path || g.MemoryBytes == 0 || g.CPUUsec == 0 {
				t.Errorf("%s: group %d is %+v, want %+v", name, i, g, want[i])
			}
		}
	}
}

// Inside a namespace the groups come only from a fresh mount of the VM's
// root, never from /sys/fs/cgroup/*/ as the namespace shows it, which are the
// distribution's own children.
func TestDistroScriptReadsTheVMRootInAPrivateMount(t *testing.T) {
	for _, want := range []string{
		`$enter unshare -m /bin/sh -s`,
		"umount /sys/fs/cgroup",
		"mount -t cgroup2 none /sys/fs/cgroup",
		"[ -e /sys/fs/cgroup/memory.current ] || vm_groups /sys/fs/cgroup",
		`[ "$enter" != none ]`,
	} {
		if !strings.Contains(SampleScript, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
}

// Before 3.0.5 WSL's own group is wsl-user/non-distro; output from a script
// that did not say which it found is read as that.
func TestGroupPathFromTheScript(t *testing.T) {
	g := ParseGroups("g.wsl.memory_bytes=1\n")
	if len(g) != 1 || g[0].CgroupPath != "/wsl-user/non-distro" {
		t.Errorf("without a path: %+v", g)
	}
	g = ParseGroups("g.wsl.memory_bytes=1\ng.wsl.path=/wsl-user/internal\ng.plugin-1.memory_bytes=2\ng.plugin-1.path=/wsl-user/plugin-1\n")
	if len(g) != 2 || g[0].Kind != KindWSL || g[0].CgroupPath != "/wsl-user/internal" || g[1].Kind != KindCgroup || g[1].CgroupPath != "/wsl-user/plugin-1" {
		t.Errorf("with paths: %+v", g)
	}
}

// From 2.9.13 a distribution with only busybox cannot see the VM's root, so
// the groups are taken from whichever distribution could, not from the first.
func TestCollectTakesTheGroupsFromADistributionThatSawThem(t *testing.T) {
	busybox := wsl30(t, "busybox")
	b, err := os.ReadFile("testdata/wsl-3.1.0-vm-root.txt")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRunner{
		running: []string{"alpine", "scratch"},
		out:     map[string]string{"alpine": busybox, "scratch": string(b)},
	}
	report, err := Collect(context.Background(), r, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Groups) != 2 {
		t.Errorf("groups %+v", report.Groups)
	}
}

// A busybox distribution reports no groups; one beside it with util-linux does.
func TestWSL31BusyboxBesideADistributionThatSeesTheRoot(t *testing.T) {
	read := func(name string) string {
		b, err := os.ReadFile("testdata/wsl-3.1.0-" + name + ".txt")
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	r := &fakeRunner{
		running: []string{"alpine", "Ubuntu"},
		out:     map[string]string{"alpine": read("busybox"), "Ubuntu": read("systemd-vm-root")},
	}
	report, err := Collect(context.Background(), r, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Groups) != 1 || report.Groups[0].Kind != KindWSL {
		t.Errorf("groups %+v", report.Groups)
	}
}
