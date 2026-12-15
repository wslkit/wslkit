package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/wsltrace"
)

// A cut-down WslCoreConfig.h / .cpp in the shapes the 3.1.0 source uses.
const fixtureH = `
enum class MemoryReclaimMode { Disabled, Gradual, DropCache };
constexpr auto ToString(MemoryReclaimMode mode)
{
    switch (mode)
    {
    case MemoryReclaimMode::Disabled:
        return "disabled";
    case MemoryReclaimMode::Gradual:
        return "gradual";
    case MemoryReclaimMode::DropCache:
        return "dropCache";
    }
}
const std::map<std::string, MemoryReclaimMode, shared::string::CaseInsensitiveCompare> MemoryReclaimModes = {
    {ToString(MemoryReclaimMode::Gradual), MemoryReclaimMode::Gradual},
    {ToString(MemoryReclaimMode::DropCache), MemoryReclaimMode::DropCache},
    {ToString(MemoryReclaimMode::Disabled), MemoryReclaimMode::Disabled}};

constexpr auto ToString(NetworkingMode config) noexcept
{
    switch (config)
    {
    case NetworkingMode::Nat:
        return "Nat";
    case NetworkingMode::Consomme:
        return "Consomme";
    }
}
const std::map<std::string, wsl::core::NetworkingMode, shared::string::CaseInsensitiveCompare> NetworkingModes{
    {ToString(NetworkingMode::Nat), NetworkingMode::Nat},
    {ToString(NetworkingMode::Consomme), NetworkingMode::Consomme},
    // Legacy alias
    {"VirtioProxy", NetworkingMode::Consomme}};

namespace ConfigSetting {
    static constexpr auto VmIdleTimeout = "wsl2.vmIdleTimeout";
    static constexpr auto NetworkingMode = "wsl2.networkingMode";
    static constexpr auto SafeMode = "wsl2.safeMode";
    static constexpr auto Nested = "wsl2.nestedVirtualization";
    static constexpr auto InstanceIdleTimeout = "general.instanceIdleTimeout";

    namespace Experimental {
        static constexpr auto NetworkingMode = "experimental.networkingMode";
        static constexpr auto AutoMemoryReclaim = "experimental.autoMemoryReclaim";
        static constexpr auto NewThing = "experimental.newThing";
    } // namespace Experimental
} // namespace ConfigSetting

struct Config
{
    int VmIdleTimeout = (60 * 1000);
    int InstanceIdleTimeout = (15 * 1000);
    bool EnableSafeMode = false;
    bool EnableNestedVirtualization = !shared::Arm64 && windows::common::helpers::IsWindows11OrAbove();
    NetworkingMode NetworkingMode = NetworkingMode::Nat;
    MemoryReclaimMode MemoryReclaim = MemoryReclaimMode::DropCache;
};
`

const fixtureCpp = `
    std::vector<ConfigKey> keys = {
        ConfigKey(ConfigSetting::VmIdleTimeout, VmIdleTimeout),
        ConfigKey(ConfigSetting::SafeMode, EnableSafeMode),
        ConfigKey(ConfigSetting::Nested, EnableNestedVirtualization),
        ConfigKey(ConfigSetting::InstanceIdleTimeout, InstanceIdleTimeout),
        ConfigKey({ConfigSetting::NetworkingMode, ConfigSetting::Experimental::NetworkingMode}, wsl::core::NetworkingModes, NetworkingMode, &NetworkingModePresence),
        ConfigKey(ConfigSetting::Experimental::AutoMemoryReclaim, wsl::core::MemoryReclaimModes, MemoryReclaim),
        ConfigKey(ConfigSetting::Experimental::NewThing, std::move(parseNewThing))};
`

func TestParseSource(t *testing.T) {
	s := parseSource(fixtureH, fixtureCpp)
	if s.Keys["experimental.newthing"] != "experimental.newThing" || s.Keys["general.instanceidletimeout"] != "general.instanceIdleTimeout" {
		t.Fatalf("keys: %v", s.Keys)
	}
	if got := s.Enums["experimental.networkingmode"]; !slices.Equal(got, []string{"Nat", "Consomme", "VirtioProxy"}) {
		t.Fatalf("networking modes, literal alias included: %v", got)
	}
	if got := s.Enums["experimental.automemoryreclaim"]; !slices.Equal(got, []string{"gradual", "dropCache", "disabled"}) {
		t.Fatalf("reclaim modes: %v", got)
	}
	for id, want := range map[string]string{
		"wsl2.vmidletimeout":             "60000",
		"general.instanceidletimeout":    "15000",
		"wsl2.safemode":                  "false",
		"wsl2.networkingmode":            "Nat",
		"experimental.automemoryreclaim": "dropCache",
	} {
		if got := s.Defaults[id]; got != want {
			t.Errorf("default %s = %q, want %q", id, got, want)
		}
	}
	if _, ok := s.Defaults["wsl2.nestedvirtualization"]; ok {
		t.Error("a default computed at run time is not comparable")
	}
}

func TestCompare(t *testing.T) {
	s := parseSource(fixtureH, fixtureCpp)
	table := []tableKey{
		{Section: "wsl2", Key: "vmIdleTimeout", Type: "int", Default: "60000", InSource: true},
		{Section: "general", Key: "instanceIdleTimeout", Type: "int", Default: "30000", InSource: true},
		{Section: "wsl2", Key: "safeMode", Type: "bool", Default: "false", InSource: true},
		{Section: "wsl2", Key: "nestedVirtualization", Type: "bool", Default: "true", InSource: true},
		{Section: "wsl2", Key: "networkingMode", Type: "enum:nat,consomme,virtioproxy", InSource: true},
		{Section: "experimental", Key: "networkingMode", Type: "enum:nat,mirrored", InSource: true, AliasOf: "wsl2.networkingMode"},
		{Section: "experimental", Key: "autoMemoryReclaim", Type: "enum:disabled,gradual,dropCache", Default: "dropcache", InSource: true},
		{Section: "wsl2", Key: "gone", Type: "bool", InSource: true},
	}
	d := compare(s, table)
	if !slices.Equal(d.NewKeys, []string{"experimental.newThing"}) || !slices.Equal(d.GoneKeys, []string{"wsl2.gone"}) {
		t.Fatalf("keys: new %v gone %v", d.NewKeys, d.GoneKeys)
	}
	if len(d.Enums) != 1 || !strings.Contains(d.Enums[0], "experimental.networkingMode") {
		t.Fatalf("enums: %v", d.Enums)
	}
	if len(d.Defaults) != 1 || !strings.Contains(d.Defaults[0], "general.instanceIdleTimeout") {
		t.Fatalf("defaults: %v", d.Defaults)
	}

	var b strings.Builder
	d.render(&b, "abc1234")
	for _, want := range []string{"`abc1234`", "### New .wslconfig keys", "`experimental.newThing`", "### Defaults that differ"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("report misses %q:\n%s", want, b.String())
		}
	}
	b.Reset()
	Drift{}.render(&b, "abc1234")
	if b.Len() != 0 {
		t.Errorf("nothing moved, nothing to say: %q", b.String())
	}
}

// The provider definitions as WslTelemetry.cpp writes them at 3.1.0.
const telemetry310 = `TRACELOGGING_DEFINE_PROVIDER(
    LxssTelemetryProvider,
    "Microsoft.Windows.Subsystem.Lxss",
    // {d90b9468-67f0-5b3b-42cc-82ac81ffd960}
    (0xd90b9468, 0x67f0, 0x5b3b, 0x42, 0xcc, 0x82, 0xac, 0x81, 0xff, 0xd9, 0x60),
    TraceLoggingOptionMicrosoftTelemetry());

TRACELOGGING_DEFINE_PROVIDER(
    WslServiceTelemetryProvider,
    "Microsoft.Windows.Lxss.Manager",
    // {b99cdb5a-039c-5046-e672-1a0de0a40211}
    (0xb99cdb5a, 0x039c, 0x5046, 0xe6, 0x72, 0x1a, 0x0d, 0xe0, 0xa4, 0x02, 0x11),
    TraceLoggingOptionMicrosoftTelemetry());

TRACELOGGING_DEFINE_PROVIDER(
    WslcTelemetryProvider,
    "Microsoft.Windows.Wslc",
    // {0383CE62-8F86-4766-AFB2-9D66A7FB1E90}
    (0x383ce62, 0x8f86, 0x4766, 0xaf, 0xb2, 0x9d, 0x66, 0xa7, 0xfb, 0x1e, 0x90),
    TraceLoggingOptionMicrosoftTelemetry());
`

func TestProvidersMatch310(t *testing.T) {
	src := parseProviders(telemetry310)
	if len(src) != 3 || src["Microsoft.Windows.Wslc"] != "0383ce62-8f86-4766-afb2-9d66a7fb1e90" {
		t.Fatalf("parsed %v", src)
	}
	if d := compareProviders(src, wsltrace.Providers); len(d) != 0 {
		t.Errorf("3.1.0 should match: %v", d)
	}
	src["Microsoft.Windows.Lxss.Manager"] = "00000000-0000-0000-0000-000000000000"
	src["Microsoft.Windows.Lxss.New"] = "11111111-0000-0000-0000-000000000000"
	if d := compareProviders(src, wsltrace.Providers); len(d) != 2 {
		t.Errorf("a changed and a new provider: %v", d)
	}
}
