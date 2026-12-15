package net

import (
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/env"
	"github.com/wslkit/wslkit/internal/probe"
)

func netEnv(build int, wslconfig string) *env.Env {
	e := env.New("t")
	e.Host.OS = env.Ok(env.OSBuild{Major: 10, Build: build}, "t")
	e.Runtime.Version = env.Ok("2.7.13.0", "t")
	if wslconfig != "" {
		e.Config.WslConfig = env.Ok(wslconfig, "t")
	} else {
		e.Config.WslConfig = env.Absent[string]("t")
	}
	e.Host.IPv6Disabled = env.Ok(uint32(0), "t")
	e.Net.HyperVFirewall = env.Ok(env.FirewallSupport{}, "t")
	e.Net.Adapters = env.Ok([]env.Adapter{
		{Name: "Ethernet", IfType: 6, Up: true, HasIPv4: true, DNSServers: []string{"192.168.1.1"}},
	}, "t")
	e.Net.Hotfixes = env.Ok(map[string]bool{}, "t")
	e.Net.Policy = env.Absent[map[string]string]("t")
	return e
}

func withVPN(e *env.Env) *env.Env {
	e.Net.Adapters.Value = append(e.Net.Adapters.Value, env.Adapter{Name: "Cisco AnyConnect", IfType: 53, Up: true, VPN: true, HasIPv4: true, DNSServers: []string{"10.0.0.2"}})
	return e
}

// #82: WSL 2.9.3 renamed virtioproxy to consomme, and 3.0.1 takes both. A
// correct setting must not be called unknown, and on a runtime from before
// the name existed it must say why WSL is using NAT.
func TestConsommeIsAKnownMode(t *testing.T) {
	for _, mode := range []string{"consomme", "Consomme", "virtioproxy"} {
		e := netEnv(19045, "[wsl2]\nnetworkingMode="+mode+"\n")
		e.Runtime.Version = env.Ok("3.0.1.0", "t")
		if r := (Mirrored{}).Run(e); r.Status != probe.OK {
			t.Errorf("%s on 3.0.1: %s %q", mode, r.Status, r.Summary)
		}
	}
	e := netEnv(19045, "[wsl2]\nnetworkingMode=consomme\n")
	e.Runtime.Version = env.Ok("2.7.14.0", "t")
	r := (Mirrored{}).Run(e)
	if r.Status != probe.Warn || !strings.Contains(r.Summary, "needs WSL 2.9.3") {
		t.Errorf("consomme on 2.7.14: %s %q", r.Status, r.Summary)
	}
}

func TestMirroredOnWindows10Fails(t *testing.T) {
	r := (Mirrored{}).Run(netEnv(19045, "[wsl2]\nnetworkingMode=mirrored\n"))
	if r.Status != probe.Fail || !strings.Contains(r.Summary, "22H2") || r.FixID != "wslconfig" {
		t.Fatalf("%s %q", r.Status, r.Summary)
	}
}

func TestMirroredIPv6Disabled(t *testing.T) {
	e := netEnv(26100, "[wsl2]\nnetworkingMode=mirrored\n")
	e.Host.IPv6Disabled = env.Ok(uint32(0xFF), "t")
	e.Net.HyperVFirewall = env.Ok(env.FirewallSupport{V1: true, V2: true}, "t")
	r := (Mirrored{}).Run(e)
	if r.Status != probe.Fail || !strings.Contains(r.Summary, "IPv6") {
		t.Fatalf("%s %q", r.Status, r.Summary)
	}
}

func TestMirroredKBRegression(t *testing.T) {
	e := withVPN(netEnv(26100, "[wsl2]\nnetworkingMode=mirrored\n"))
	e.Net.HyperVFirewall = env.Ok(env.FirewallSupport{V1: true, V2: true}, "t")
	e.Net.Hotfixes = env.Ok(map[string]bool{"KB5068861": true}, "t")
	r := (Mirrored{}).Run(e)
	if r.Status != probe.Warn || !strings.Contains(r.Summary, "KB5068861") {
		t.Fatalf("%s %q", r.Status, r.Summary)
	}
	e.Net.Hotfixes.Value["KB5068861"] = false
	if r := (Mirrored{}).Run(e); r.Status != probe.OK || !strings.Contains(r.Detail, "VPN adapter up") {
		t.Fatalf("without KB -> %s %q", r.Status, r.Detail)
	}
}

// DefaultNetworkingMode is a DWORD default that .wslconfig overrides, unless
// AllowNetworkingModeUserSetting=0 (WslCoreConfig.cpp at 3.1.0).
func TestPolicyOverridesConfig(t *testing.T) {
	e := netEnv(26100, "[wsl2]\nnetworkingMode=mirrored\n")
	e.Net.Policy = env.Ok(map[string]string{"DefaultNetworkingMode": "1"}, "t")
	if mode, _, fromPolicy := Mode(e); mode != "mirrored" || fromPolicy {
		t.Fatalf("a default .wslconfig may override: mode=%s policy=%v", mode, fromPolicy)
	}

	e.Net.Policy.Value["AllowNetworkingModeUserSetting"] = "0"
	mode, _, fromPolicy := Mode(e)
	if mode != "nat" || !fromPolicy {
		t.Fatalf("mode=%s policy=%v", mode, fromPolicy)
	}
	r := (Mirrored{}).Run(e)
	if r.Status != probe.Warn || !strings.Contains(r.Summary, "policy") {
		t.Fatalf("%s %q", r.Status, r.Summary)
	}
}

func TestPolicyDefaultWithoutConfig(t *testing.T) {
	e := netEnv(26100, "")
	e.Net.HyperVFirewall = env.Ok(env.FirewallSupport{V1: true, V2: true}, "t")
	e.Net.Policy = env.Ok(map[string]string{"DefaultNetworkingMode": "3"}, "t")
	if mode, explicit, fromPolicy := Mode(e); mode != "mirrored" || explicit || !fromPolicy {
		t.Fatalf("mode=%s explicit=%v policy=%v", mode, explicit, fromPolicy)
	}
	if r := (Mirrored{}).Run(e); r.Status != probe.OK || !strings.Contains(r.Detail, "group policy DefaultNetworkingMode") {
		t.Fatalf("a policy default is not a finding: %s %q", r.Status, r.Detail)
	}

	for _, bad := range []string{"2", "mirrored"} {
		e.Net.Policy.Value["DefaultNetworkingMode"] = bad
		if mode, _, fromPolicy := Mode(e); mode != "nat" || fromPolicy {
			t.Errorf("%s: WSL ignores it: mode=%s policy=%v", bad, mode, fromPolicy)
		}
		if r := (Mirrored{}).Run(e); r.Status != probe.Warn || !strings.Contains(r.Summary, "ignores it") {
			t.Errorf("%s: %s %q", bad, r.Status, r.Summary)
		}
	}
}

// #147: before 3.1.0 a policy-selected mirrored mode with firewall=false fell
// back to NAT (microsoft/WSL#42163).
func TestPolicyMirroredFirewallOff(t *testing.T) {
	e := netEnv(26100, "[wsl2]\nfirewall=false\n")
	e.Net.Policy = env.Ok(map[string]string{"DefaultNetworkingMode": "3"}, "t")
	e.Runtime.Version = env.Ok("3.0.5.0", "t")
	r := (Mirrored{}).Run(e)
	if r.Status != probe.Fail || !strings.Contains(r.Summary, "#42163") || !strings.Contains(r.FixHint, "remove firewall=false") {
		t.Fatalf("3.0.5: %s %q hint %q", r.Status, r.Summary, r.FixHint)
	}
	e.Runtime.Version = env.Ok("3.1.0.0", "t")
	if r := (Mirrored{}).Run(e); r.Status == probe.Fail || !strings.Contains(r.Detail, "firewall=false is ignored") {
		t.Fatalf("3.1.0: %s %q", r.Status, r.Detail)
	}
	// Mirrored chosen in .wslconfig was never affected.
	e = netEnv(26100, "[wsl2]\nnetworkingMode=mirrored\nfirewall=false\n")
	e.Runtime.Version = env.Ok("3.0.5.0", "t")
	if r := (Mirrored{}).Run(e); r.Status == probe.Fail {
		t.Fatalf("user-selected mirrored: %s %q", r.Status, r.Summary)
	}
}

func TestNatFirewallWithoutV2(t *testing.T) {
	e := netEnv(26100, "[wsl2]\nfirewall=true\n")
	e.Net.HyperVFirewall = env.Ok(env.FirewallSupport{V1: true}, "t")
	r := (Mirrored{}).Run(e)
	if r.Status != probe.Warn || !strings.Contains(r.Summary, "Hyper-V firewall is not supported") {
		t.Fatalf("%s %q", r.Status, r.Summary)
	}
	if r := (Mirrored{}).Run(netEnv(26100, "")); r.Status != probe.OK {
		t.Fatalf("defaults -> %s %q", r.Status, r.Summary)
	}
}

func TestDNSVpnNat(t *testing.T) {
	// Windows 10: dnsTunneling unavailable, NAT + VPN -> WARN pointing at wsl-vpnkit.
	r := (DNS{}).Run(withVPN(netEnv(19045, "")))
	if r.Status != probe.Warn || !strings.Contains(r.FixHint, "wsl-vpnkit") {
		t.Fatalf("%s %q", r.Status, r.FixHint)
	}
	// Windows 11 default (tunneling on) -> OK.
	if r := (DNS{}).Run(withVPN(netEnv(26100, ""))); r.Status != probe.OK {
		t.Fatalf("win11 default -> %s %q", r.Status, r.Summary)
	}
	// Explicitly off on Windows 11 -> WARN.
	if r := (DNS{}).Run(withVPN(netEnv(26100, "[wsl2]\ndnsTunneling=false\n"))); r.Status != probe.Warn {
		t.Fatalf("tunneling off -> %s", r.Status)
	}
	// Uncollected adapters -> skipped.
	e := env.New("t")
	if r := (DNS{}).Run(e); r.Status != probe.Skipped {
		t.Fatalf("uncollected -> %s", r.Status)
	}
}

// 2.4.5 announced bridged networking would be deprecated and 2.5.6 brought it
// back (#125); what WSL refuses is bridged without a vmSwitch.
func TestBridged(t *testing.T) {
	for _, tc := range []struct {
		runtime, cfg string
		want         probe.Status
		frag         string
	}{
		{"2.7.13.0", "[wsl2]\nnetworkingMode=bridged\nvmSwitch=External\n", probe.OK, ""},
		{"3.0.5.0", "[wsl2]\nnetworkingMode=bridged\nvmSwitch=External\n", probe.OK, ""},
		{"2.4.5.0", "[wsl2]\nnetworkingMode=bridged\nvmSwitch=External\n", probe.Warn, "2.5.6"},
		{"3.0.5.0", "[wsl2]\nnetworkingMode=bridged\n", probe.Fail, "vmSwitch"},
	} {
		e := netEnv(26100, tc.cfg)
		e.Runtime.Version = env.Ok(tc.runtime, "t")
		r := (Mirrored{}).Run(e)
		if r.Status != tc.want || !strings.Contains(r.Summary, tc.frag) || strings.Contains(r.Detail, "is deprecated since") {
			t.Errorf("%s %q -> %s %q", tc.runtime, tc.cfg, r.Status, r.Summary)
		}
	}
}
