// Package env defines the environment snapshot that collectors fill and probes
// read. It is pure data: no Windows imports, so it builds everywhere and
// round-trips through JSON (schema wslkit/env/v1).
package env

import (
	"errors"
	"time"

	"github.com/wslkit/wslkit/internal/ext4"
)

const Schema = "wslkit/env/v1"

// ErrKind classifies why a Field has no value. Probes map these to UNKNOWN or
// SKIPPED; they must never map them to OK or FAIL.
type ErrKind string

const (
	ErrNone           ErrKind = ""
	ErrNotPresent     ErrKind = "not_present"     // the thing does not exist (no .wslconfig, no distros)
	ErrNeedsElevation ErrKind = "needs_elevation" // access denied unelevated
	ErrVMWakeRefused  ErrKind = "vm_wake_refused" // would have run wsl.exe; not allowed
	ErrTimeout        ErrKind = "timeout"
	ErrUnsupported    ErrKind = "unsupported" // e.g. collector not implemented on this OS
	ErrOther          ErrKind = "error"
)

// Field is a collected value with provenance. Source names where it came from
// ("HKCU\...\Lxss", "Win32_OptionalFeature", "wslservice.exe version").
type Field[T any] struct {
	Value   T       `json:"value"`
	Source  string  `json:"source,omitempty"`
	ErrKind ErrKind `json:"err_kind,omitempty"`
	Err     string  `json:"err,omitempty"`
}

func Ok[T any](v T, source string) Field[T] {
	return Field[T]{Value: v, Source: source}
}

func Fail[T any](kind ErrKind, source string, err error) Field[T] {
	f := Field[T]{Source: source, ErrKind: kind}
	if err != nil {
		f.Err = err.Error()
	}
	if f.ErrKind == ErrNone {
		f.ErrKind = ErrOther
	}
	return f
}

// Absent is a Field whose value legitimately does not exist.
func Absent[T any](source string) Field[T] {
	return Field[T]{Source: source, ErrKind: ErrNotPresent}
}

func (f Field[T]) OK() bool             { return f.ErrKind == ErrNone }
func (f Field[T]) Absent() bool         { return f.ErrKind == ErrNotPresent }
func (f Field[T]) NeedsElevation() bool { return f.ErrKind == ErrNeedsElevation }

// Collected is false for a zero Field: a collector never wrote it, typically
// because the snapshot predates the field. Probes should SKIP, not judge.
func (f Field[T]) Collected() bool { return f.Source != "" || f.ErrKind != ErrNone }

var ErrNeedsElevationSentinel = errors.New("requires elevation")

// Env is everything a probe may look at. Collectors fill disjoint sub-structs
// concurrently; nothing reads Env until collection is complete.
type Env struct {
	Schema      string    `json:"schema"`
	Tool        string    `json:"tool"` // "wslkit 0.1.0"
	CollectedAt time.Time `json:"collected_at"`
	Elevated    bool      `json:"elevated"`
	VMWakeOK    bool      `json:"vm_wake_allowed"`
	UserProfile string    `json:"user_profile,omitempty"` // for redaction; scrubbed in --report
	Hostname    string    `json:"hostname,omitempty"`

	Host     Host             `json:"host"`
	Net      Net              `json:"net"`
	Runtime  Runtime          `json:"runtime"`
	Distros  Field[[]Distro]  `json:"distros"`
	Config   Config           `json:"config"`
	Defender Defender         `json:"defender"`
	Events   Events           `json:"events"`
	Procs    Procs            `json:"procs"`
	Plugins  Field[[]Plugin]  `json:"plugins"`
	Agent    Field[AgentInfo] `json:"agent"`
	// WSLC is what wslc's sessions look like. Only a session whose VM is
	// already running is tested; wslkit never starts one.
	WSLC Field[WSLCInfo] `json:"wslc"`
	// VM is what every distribution sees alike, because it belongs to the
	// utility VM rather than to any one of them: its devices, its processor
	// and the kernel's binfmt_misc table. Read in one running distribution;
	// never by starting one.
	VM Field[VMFacts] `json:"vm,omitzero"`

	// Collectors records how long each collector took and whether it errored,
	// so a slow or broken machine is visible in the snapshot itself.
	Collectors map[string]CollectorStat `json:"collectors,omitempty"`
}

type CollectorStat struct {
	DurationMS int64  `json:"duration_ms"`
	Err        string `json:"err,omitempty"`
	TimedOut   bool   `json:"timed_out,omitempty"`
}

type OSBuild struct {
	Major          int    `json:"major"`
	Minor          int    `json:"minor"`
	Build          int    `json:"build"`
	UBR            int    `json:"ubr"`
	ProductName    string `json:"product_name,omitempty"`
	DisplayVersion string `json:"display_version,omitempty"` // "22H2"
	EditionID      string `json:"edition_id,omitempty"`
}

// IsWindows11 is true for builds 22000 and later.
func (b OSBuild) IsWindows11() bool { return b.Build >= 22000 }

type Service struct {
	Exists    bool   `json:"exists"`
	State     string `json:"state,omitempty"`      // Running, Stopped, StartPending...
	StartType string `json:"start_type,omitempty"` // Auto, Manual, Disabled
	Display   string `json:"display,omitempty"`
}

type Host struct {
	Arch              string                    `json:"arch"` // amd64, arm64
	OS                Field[OSBuild]            `json:"os"`
	HypervisorPresent Field[bool]               `json:"hypervisor_present"`
	TotalMemoryBytes  Field[uint64]             `json:"total_memory_bytes"`
	Features          Field[map[string]int]     `json:"features"` // Win32_OptionalFeature InstallState: 1 enabled, 2 disabled, 3 absent
	Services          Field[map[string]Service] `json:"services"`
	PendingReboot     Field[bool]               `json:"pending_reboot"`
	IPv6Disabled      Field[uint32]             `json:"ipv6_disabled_components"` // Tcpip6 DisabledComponents, 0 if unset
}

// Adapter is one network interface as seen by GetAdaptersAddresses.
type Adapter struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	IfType      uint32 `json:"if_type"`
	Up          bool   `json:"up"`
	// VPN mirrors WSL's own rule: IF_TYPE_PPP (23) or IF_TYPE_PROP_VIRTUAL (53).
	VPN        bool     `json:"vpn"`
	Loopback   bool     `json:"loopback,omitempty"`
	Tunnel     bool     `json:"tunnel,omitempty"`
	DNSServers []string `json:"dns_servers,omitempty"`
	DNSSuffix  string   `json:"dns_suffix,omitempty"`
	HasIPv4    bool     `json:"has_ipv4"`
	HasIPv6    bool     `json:"has_ipv6"`
}

// FirewallSupport mirrors WSL's GetHyperVFirewallSupportVersion probe.
type FirewallSupport struct {
	DisabledByRegistry bool `json:"disabled_by_registry"` // MpsSvc\Parameters\HyperVFirewallDisable = 1
	V1                 bool `json:"v1"`                   // MSFT_NetFirewallHyperVVMCreator class present (mirrored mode)
	V2                 bool `json:"v2"`                   // MSFT_NetFirewallHyperVProfile instances (NAT too)
}

// PortSpan is a run of ports, both ends included.
type PortSpan struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// PortPool is one protocol's dynamic port range and the exclusions inside
// Windows' table, as `netsh int ipv4 show dynamicport` and `show
// excludedportrange` print them. Mirrored networking reserves a contiguous run
// of ports for the VM, and exclusions WinNAT and Hyper-V add at runtime are
// what fragment the range (microsoft/WSL#41812).
type PortPool struct {
	Dynamic  PortSpan   `json:"dynamic"`
	Excluded []PortSpan `json:"excluded,omitempty"`
}

type Net struct {
	Adapters       Field[[]Adapter]       `json:"adapters"`
	HyperVFirewall Field[FirewallSupport] `json:"hyperv_firewall"`
	// TCPPorts and UDPPorts are what mirrored networking reserves its ports
	// from. Read always: netsh answers in milliseconds and needs no elevation.
	TCPPorts Field[PortPool] `json:"tcp_ports,omitzero"`
	UDPPorts Field[PortPool] `json:"udp_ports,omitzero"`
	// Hotfixes holds presence for the KBs wslkit cares about (only queried
	// when the configuration makes them relevant). Key is "KB5068861".
	Hotfixes Field[map[string]bool] `json:"hotfixes"`
	// Policy holds values under HKLM\Software\Policies\WSL (src/windows/inc/wslpolicies.h:
	// AllowWSL, AllowWSL1, AllowInboxWSL, DefaultNetworkingMode, AllowNetworkingModeUserSetting,
	// AllowFirewallUserSetting, AllowNestedVirtualization, AllowDiskMount, ...). Absent when
	// the key does not exist. Values are rendered as strings.
	Policy Field[map[string]string] `json:"policy"`
}

// VPNAdapters returns the up VPN adapters, if collected.
func (n Net) VPNAdapters() []Adapter {
	if !n.Adapters.OK() {
		return nil
	}
	var out []Adapter
	for _, a := range n.Adapters.Value {
		if a.Up && a.VPN {
			out = append(out, a)
		}
	}
	return out
}

// Feature install states as reported by Win32_OptionalFeature. FeatureUnknown
// means the query did not return that feature at all.
const (
	FeatureUnknown  = 0
	FeatureEnabled  = 1
	FeatureDisabled = 2
	FeatureAbsent   = 3
)

// Feature returns the install state of an optional feature (case-insensitive),
// or FeatureUnknown when features were not collected or the name is missing.
func (h Host) Feature(name string) int {
	if !h.Features.OK() {
		return FeatureUnknown
	}
	for k, v := range h.Features.Value {
		if equalFold(k, name) {
			return v
		}
	}
	return FeatureUnknown
}

type Runtime struct {
	// Version of the Store/MSI runtime from wslservice.exe, e.g. "2.7.13.0". Absent if only inbox WSL exists.
	Version         Field[string] `json:"version"`
	InstallLocation Field[string] `json:"install_location"`
	AppxFullName    Field[string] `json:"appx_full_name"`
	MSIVersion      Field[string] `json:"msi_version"`
	InboxWslVersion Field[string] `json:"inbox_wsl_version"` // C:\Windows\System32\wsl.exe file version
	KernelVersion   Field[string] `json:"kernel_version_hklm"`
	NatNetwork      Field[string] `json:"nat_network"`
	// COMClassRegistered: HKCR\CLSID\{a9b7a1b9-0671-405c-95f1-e0612cb4ce7e} (CLSID_LxssUserSession,
	// the Store/MSI wslservice class) exists. Missing => REGDB_E_CLASSNOTREG (0x80040154).
	COMClassRegistered Field[bool] `json:"com_class_registered"`
	// LatestStable known to the tool (embedded data, or fetched with --online).
	LatestStable       Field[string] `json:"latest_stable"`
	LatestStableSource string        `json:"latest_stable_source,omitempty"`
	// LatestPrerelease is the newest pre-release, when --online found one
	// newer than the stable release. Empty otherwise.
	LatestPrerelease string `json:"latest_prerelease,omitempty"`
	// InstallLog is the end of WSL's own install log, for bug reports.
	// Absent when WSL has never logged an install.
	InstallLog Field[InstallLog] `json:"install_log,omitzero"`
}

// InstallLog is what WSL's installer leaves behind (install.cpp at 3.0.5 and
// 3.1.0; diagnostics/collect-wsl-logs.ps1 gathers the same files).
type InstallLog struct {
	// Path is the high-level log every install and update appends to,
	// %SystemRoot%\Temp\wsl-install-log.txt: one line per step.
	Path string `json:"path"`
	// Tail is its last lines, oldest first.
	Tail []string `json:"tail"`
	// MSILogs are the verbose Windows Installer logs WSL keeps only when an
	// install, update or uninstall failed: %TEMP%\wsl-install-logs.txt and
	// %TEMP%\wsl-uninstall-logs.txt.
	MSILogs []LogFile `json:"msi_logs,omitempty"`
}

type LogFile struct {
	Path     string    `json:"path"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modified"`
}

// Distro mirrors one HKCU\...\Lxss\{guid} key plus VHDX facts.
type Distro struct {
	GUID        string `json:"guid"`
	Name        string `json:"name"`
	IsDefault   bool   `json:"is_default"`
	BasePath    string `json:"base_path"`
	VhdFileName string `json:"vhd_file_name,omitempty"`
	Version     int    `json:"version"` // 1 or 2
	State       int    `json:"state"`   // 1 normal, 3 installing, 4 uninstalling (Lxss)
	Flags       int    `json:"flags"`
	DefaultUid  int    `json:"default_uid"`
	RunOOBE     int    `json:"run_oobe"`
	Modern      int    `json:"modern"`
	Flavor      string `json:"flavor,omitempty"`
	OsVersion   string `json:"os_version,omitempty"`
	// PackageFamilyName names the Windows package (the Store, any appx)
	// that installed the distribution, when one did.
	PackageFamilyName string         `json:"package_family_name,omitempty"`
	ValueNames        []string       `json:"value_names,omitempty"`
	Vhd               Field[VhdInfo] `json:"vhd"`
	// Ext4 is the guest filesystem's own account of itself, read out of the
	// VHDX at a fixed offset. It is the one thing a stopped distribution
	// still answers: the kernel writes its errors into the superblock, and
	// they are still there after the boot that failed. The parser's type is
	// used as it stands, so the JSON and the parser cannot drift apart.
	Ext4       Field[ext4.Super] `json:"ext4,omitzero"`
	VolumeFree Field[uint64]     `json:"volume_free_bytes"`
	// Running comes from `wsl --list --running`, which is a passive query:
	// measured against a stopped VM it does not start one.
	Running Field[bool] `json:"running"`
	// WslConf is the distribution's own /etc/wsl.conf, read over
	// \\wsl.localhost. Only attempted for a running distribution: reaching
	// into a stopped one would start it, which a read-only diagnosis must
	// not do.
	WslConf Field[string] `json:"wsl_conf,omitempty"`
	// ZoneFiles counts the :Zone.Identifier files left behind when a
	// download is saved into the distribution over \\wsl.localhost. Same
	// rule as WslConf: running distributions only.
	ZoneFiles Field[ZoneScan] `json:"zone_files,omitempty"`
	// Watchers are processes in this distribution that watch files, working
	// on a mounted Windows drive where watching does not work. Read from
	// /proc over \\wsl.localhost, running distributions only.
	Watchers Field[[]WatchProc] `json:"watchers,omitempty"`
	// Systemd is the state of systemd and of the default user's session,
	// read by one script run as root in a running distribution. Same rule
	// as WslConf: running distributions only.
	Systemd Field[SystemdState] `json:"systemd,omitzero"`
}

// SystemdState is what SYS001 needs to tell a healthy systemd distribution
// from the several ways its user session fails (microsoft/WSL#13826).
type SystemdState struct {
	// PID1 is /proc/1/comm: "systemd" when systemd is running as init.
	PID1 string `json:"pid1"`
	// System is `systemctl is-system-running`: running, degraded,
	// starting, maintenance... Empty when PID 1 is not systemd.
	System string `json:"system,omitempty"`
	// Failed are the failed units, at most a handful.
	Failed []string `json:"failed,omitempty"`
	// UID is the distribution's default user (DefaultUid).
	UID int `json:"uid"`
	// UserKnown says that uid is in /etc/passwd.
	UserKnown bool `json:"user_known"`
	// UserService is `systemctl is-active user@<uid>.service`.
	UserService string `json:"user_service,omitempty"`
	// RunUser is /run/user/<uid>: exists, owner and mode.
	RunUserExists bool   `json:"run_user_exists"`
	RunUserOwner  int    `json:"run_user_owner,omitempty"`
	RunUserMode   string `json:"run_user_mode,omitempty"`
	// PAMSystemd says some file under /etc/pam.d loads pam_systemd, which
	// is what starts the user session at login.
	PAMSystemd bool `json:"pam_systemd"`
	// UserProcs counts the default user's processes, and UserProcsXDG those
	// of them with XDG_RUNTIME_DIR set; XDG is the first value seen. Read
	// from existing processes rather than by logging in, because a login
	// would start the user session and change what is being diagnosed.
	UserProcs    int    `json:"user_procs"`
	UserProcsXDG int    `json:"user_procs_xdg"`
	XDG          string `json:"xdg_runtime_dir,omitempty"`
}

// WatchProc is one file-watching process working on the Windows filesystem.
//
// The command line is deliberately not kept: it is where tokens and passwords
// end up, and the tool's name and its directory are the whole of what the
// finding needs.
type WatchProc struct {
	// Name is the tool, as the user would name it.
	Name string `json:"name"`
	// Dir is where it is working, which is what makes it a finding.
	Dir string `json:"dir"`
}

// ZoneScan is the result of looking for :Zone.Identifier files in one
// distribution. The walk is bounded, so Truncated says whether what it found is
// all there is.
type ZoneScan struct {
	Count int `json:"count"`
	// Paths are examples, as they appear inside the distribution, capped at
	// a handful. The count is the finding; these make it actionable.
	Paths []string `json:"paths,omitempty"`
	// Truncated means the walk hit its own limit and stopped early, so Count
	// is a floor rather than a total.
	Truncated bool `json:"truncated,omitempty"`
}

type VhdInfo struct {
	Path           string `json:"path"`
	FileSize       uint64 `json:"file_size"`
	MagicOK        bool   `json:"magic_ok"`
	HeaderOK       bool   `json:"header_ok"`
	VirtualSize    uint64 `json:"virtual_size"`
	BlockSize      uint32 `json:"block_size"`
	AllocatedBytes uint64 `json:"allocated_bytes"` // payload blocks fully present × block size
	Sparse         bool   `json:"sparse"`
	Compressed     bool   `json:"compressed"`
	Encrypted      bool   `json:"encrypted"`
	OwnerSID       string `json:"owner_sid,omitempty"`
	// Owner classifies OwnerSID relative to the collecting user:
	// "current_user", "administrators", "system", "other", or "" when unknown.
	Owner string `json:"owner,omitempty"`
	// UserReadable says whether the signed-in user, unelevated, may read the
	// file; nil when it could not be checked. WSL 3.0.5 and later open the
	// disk as that user and fail to attach it when they cannot.
	UserReadable *bool `json:"user_readable,omitempty"`
	// BroadAccess names the groups covering every signed-in user
	// (Everyone, Authenticated Users, Users) that the file's access list
	// lets at its contents. WSL 3.0.2 and later create disks owner-only;
	// before 3.1.0, wsl --manage --move to another volume left the
	// destination folder's inherited list (microsoft/WSL#42487).
	BroadAccess []string `json:"broad_access,omitempty"`
	// DACLInherited is true when the access list follows the folder's.
	DACLInherited bool `json:"dacl_inherited,omitempty"`
	// UnregisterSiblings names the rootfs and temp folders beside the disk.
	// Before 3.1.0, wsl --unregister of a WSL 2 distribution deletes them
	// too (microsoft/WSL#42208); a folder imported in place can hold
	// someone's own.
	UnregisterSiblings []string `json:"unregister_siblings,omitempty"`
	ParseErr           string   `json:"parse_err,omitempty"`
}

// Well-known owner classifications for VhdInfo.Owner.
const (
	OwnerCurrentUser    = "current_user"
	OwnerAdministrators = "administrators"
	OwnerSystem         = "system"
	OwnerOther          = "other"
)

type Config struct {
	WslConfigPath string        `json:"wslconfig_path"`
	WslConfig     Field[string] `json:"wslconfig"` // raw text; Absent if the file does not exist
	// PathsExist records, for every path-typed value in .wslconfig (kernel,
	// kernelModules, swapFile, ...), whether the file exists. Keys are the
	// unescaped path, lower-cased.
	PathsExist map[string]bool `json:"paths_exist,omitempty"`
	// PathsReadable records, for the paths in PathsExist that exist, whether
	// the signed-in user, unelevated, may read them. Same keys. WSL 3.0.5 and
	// later open a custom kernel and kernel-modules disk as that user.
	PathsReadable map[string]bool `json:"paths_readable,omitempty"`
}

type Exclusions struct {
	Paths      []string `json:"paths"`
	Processes  []string `json:"processes"`
	Extensions []string `json:"extensions"`
}

type Defender struct {
	Present         Field[bool]       `json:"present"`
	RealtimeEnabled Field[bool]       `json:"realtime_enabled"`
	RunningMode     Field[string]     `json:"running_mode"`
	Exclusions      Field[Exclusions] `json:"exclusions"` // ErrNeedsElevation unelevated
}

type Event struct {
	Channel  string    `json:"channel"`
	Provider string    `json:"provider"`
	ID       int       `json:"id"`
	Level    int       `json:"level"`
	Time     time.Time `json:"time"`
	Message  string    `json:"message,omitempty"`
}

type ChannelInfo struct {
	Records uint64 `json:"records"`
}

type Events struct {
	Window   time.Duration                 `json:"window_ns"`
	Channels map[string]Field[ChannelInfo] `json:"channels"`
	// Recent WSL-relevant events within Window: WER/Application Error for wsl*.exe,
	// Kernel-Power 42/107, VmSwitch errors.
	Recent Field[[]Event] `json:"recent"`
}

type Procs struct {
	VmmemName         string        `json:"vmmem_name,omitempty"` // "vmmemWSL" or "vmmem"
	VmmemWorkingSet   Field[uint64] `json:"vmmem_working_set"`
	WslServiceRunning Field[bool]   `json:"wslservice_running"`
}

// Plugin is one value under HKLM\...\Lxss\Plugins, checked the way
// PluginManager::LoadPlugins does: REG_SZ type, unique path, valid Authenticode
// signature (official builds), and the WSLPluginAPI_EntryPointV1 export.
type Plugin struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	ValueType string `json:"value_type,omitempty"` // REG_SZ expected; anything else is skipped by WSL
	Exists    bool   `json:"exists"`
	Version   string `json:"version,omitempty"`
	Duplicate bool   `json:"duplicate,omitempty"` // same DLL path as an earlier value
	// Signature: "trusted", "unsigned", "bad_digest", "untrusted_root", "error:<hr>", or "" if not checked.
	Signature string `json:"signature,omitempty"`
	// EntryPoint: true when the export table lists WSLPluginAPI_EntryPointV1; ExportsErr says why it could not be read.
	EntryPoint bool   `json:"entry_point"`
	ExportsErr string `json:"exports_err,omitempty"`
}

// AgentInfo summarises the wslkit guest-agent daemon on the Windows side, read
// from its status file. Absent when the daemon has never run.
type AgentInfo struct {
	PID        int       `json:"pid"`
	Alive      bool      `json:"alive"`
	Version    string    `json:"version,omitempty"`
	VMID       string    `json:"vm_id,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
	Guests     []string  `json:"guests"` // connected distro names
	LastError  string    `json:"last_error,omitempty"`
	Autostart  bool      `json:"autostart"`
	AllowedNum int       `json:"allowed_targets"`
}

// WSLCInfo is what doctor found out about wslc, the container CLI in the WSL
// 2.9 pre-releases. Asking a session anything boots its VM, so only sessions
// whose VM is already running are asked.
type WSLCInfo struct {
	Version  string        `json:"version,omitempty"`
	Sessions []WSLCSession `json:"sessions"`
}

// WSLCSession is one wslc session and what DNS its containers get.
type WSLCSession struct {
	Name string `json:"name"`
	// Running says the session's VM was up. Only a running one is tested:
	// asking a stopped one anything would boot it.
	Running bool `json:"running"`
	// Resolvers are the IPv4 nameservers in the session VM's resolv.conf.
	// They are what a container is given: IPv6 ones are dropped for a
	// container without IPv6, which is the default.
	Resolvers []WSLCResolver `json:"resolvers"`
	// Public is the same query sent to a public resolver, to tell a broken
	// resolver apart from no network at all.
	Public WSLCResolver `json:"public"`
	Err    string       `json:"err,omitempty"`
}

// WSLCResolver is one DNS query and how it went: a DNS status such as
// NOERROR or SERVFAIL, or "timeout".
type WSLCResolver struct {
	Addr   string `json:"addr"`
	Status string `json:"status"`
}

// VMFacts is what one running distribution says about the utility VM.
type VMFacts struct {
	// ReadFrom is the distribution the script ran in.
	ReadFrom string `json:"read_from"`
	// KVM says /dev/kvm exists: nested virtualization reached the guest.
	KVM bool `json:"kvm"`
	// VirtFlags says /proc/cpuinfo lists vmx or svm, the processor
	// extensions the VM was given. Without them there can be no KVM.
	VirtFlags bool `json:"virt_flags"`
	// CPUVendor is /proc/cpuinfo's vendor_id: GenuineIntel, AuthenticAMD.
	CPUVendor string `json:"cpu_vendor,omitempty"`
	// BinfmtMounted says /proc/sys/fs/binfmt_misc is mounted at all.
	BinfmtMounted bool `json:"binfmt_mounted"`
	// Binfmt are the kernel's registered handlers. The table belongs to the
	// kernel, not to a distribution, so it is the same from every one.
	Binfmt []BinfmtEntry `json:"binfmt,omitempty"`
}

// BinfmtEntry is one file under /proc/sys/fs/binfmt_misc.
type BinfmtEntry struct {
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Interpreter string `json:"interpreter,omitempty"`
	Flags       string `json:"flags,omitempty"`
	Offset      int    `json:"offset,omitempty"`
	// Magic is the hex the kernel prints; 4d5a is "MZ", the start of every
	// Windows executable. Extension is set instead for a handler that
	// matches by file name.
	Magic     string `json:"magic,omitempty"`
	Extension string `json:"extension,omitempty"`
}

// New returns an Env with schema and defaults set.
func New(tool string) *Env {
	return &Env{
		Schema:      Schema,
		Tool:        tool,
		CollectedAt: time.Now().UTC(),
		Events:      Events{Channels: map[string]Field[ChannelInfo]{}},
	}
}

// DistroList returns the distro slice or nil.
func (e *Env) DistroList() []Distro {
	if !e.Distros.OK() {
		return nil
	}
	return e.Distros.Value
}

// Service looks up a service by name (case-insensitive) if services were collected.
func (e *Env) Service(name string) (Service, bool) {
	if !e.Host.Services.OK() {
		return Service{}, false
	}
	for k, v := range e.Host.Services.Value {
		if equalFold(k, name) {
			return v, true
		}
	}
	return Service{}, false
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
