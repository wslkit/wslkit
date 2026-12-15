// Package wsltrace reads WSL's own ETW events, as `wslkit log trace` captures
// them around a reproduction.
//
// WSL instruments itself with TraceLogging providers (WslTelemetry.cpp). They
// record where the service failed, by source file and line and HRESULT, which
// settings it applied to the VM, and the guest kernel log, even of a VM that
// has since gone down. Nothing keeps those events: there is no Event Log
// channel and no autologger, so they exist only for a session that was running
// when the failure happened. See docs/research/2026-12-etw.md.
//
// The capture is Windows-only (logman starts and stops the session, tracerpt
// decodes it to XML); this package only parses that XML, picks out what a
// diagnosis uses, and renders it, so it is tested anywhere.
package wsltrace

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wslkit/wslkit/internal/redact"
)

// Provider is one ETW provider a capture enables.
type Provider struct {
	Name string
	GUID string
}

// Providers are WSL's own, from WslTelemetry.cpp and diagnostics/wsl.wprp at
// 3.1.0. Microsoft's WPR profile enables about 45 more, for Hyper-V storage,
// compute and networking; in the captures behind the research note everything
// a diagnosis used came from the first two.
var Providers = []Provider{
	{"Microsoft.Windows.Lxss.Manager", "b99cdb5a-039c-5046-e672-1a0de0a40211"},
	{"Microsoft.Windows.Subsystem.Lxss", "d90b9468-67f0-5b3b-42cc-82ac81ffd960"},
	{"Microsoft.Windows.Wslc", "0383ce62-8f86-4766-afb2-9d66a7fb1e90"},
	{"wslclient", "8cbb7724-7223-5d6f-8137-564dac45104d"},
	{"wslapi", "beb94edf-1a7b-5058-0696-ff9e6b1798d1"},
}

// ProviderFile is the providers in logman's -pf format: one per line, the
// GUID, every keyword and the verbose level.
func ProviderFile() string {
	var b strings.Builder
	for _, p := range Providers {
		fmt.Fprintf(&b, "{%s} 0xffffffffffffffff 0xff\r\n", p.GUID)
	}
	return b.String()
}

// Field is one named value of an event, in the order the event carries them.
type Field struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Event is one decoded event.
type Event struct {
	Time     time.Time `json:"time"`
	Provider string    `json:"provider"`
	// Name is the TraceLogging event name, which tracerpt puts in the task:
	// Error, CreateInstanceEnd, GuestLog and so on.
	Name   string  `json:"name"`
	Fields []Field `json:"fields,omitempty"`
}

// Get returns a field's value, or "".
func (e Event) Get(name string) string {
	for _, f := range e.Fields {
		if f.Name == name {
			return f.Value
		}
	}
	return ""
}

type xmlEvents struct {
	Events []struct {
		System struct {
			Provider struct {
				Name string `xml:"Name,attr"`
			} `xml:"Provider"`
			TimeCreated struct {
				SystemTime string `xml:"SystemTime,attr"`
			} `xml:"TimeCreated"`
		} `xml:"System"`
		Data []struct {
			Name  string `xml:"Name,attr"`
			Value string `xml:",chardata"`
		} `xml:"EventData>Data"`
		Task string `xml:"RenderingInfo>Task"`
	} `xml:"Event"`
}

// Parse reads what `tracerpt <etl> -of XML` wrote. Events from providers
// other than WSL's (the session's own header) are left out.
func Parse(r io.Reader) ([]Event, error) {
	var x xmlEvents
	if err := xml.NewDecoder(r).Decode(&x); err != nil {
		return nil, fmt.Errorf("wsltrace: reading tracerpt's XML: %w", err)
	}
	known := map[string]bool{}
	for _, p := range Providers {
		known[p.Name] = true
	}
	var out []Event
	for _, xe := range x.Events {
		if !known[xe.System.Provider.Name] {
			continue
		}
		e := Event{Provider: xe.System.Provider.Name, Name: strings.TrimSpace(xe.Task)}
		if t, err := time.Parse(time.RFC3339Nano, xe.System.TimeCreated.SystemTime); err == nil {
			e.Time = t
		}
		for _, d := range xe.Data {
			if d.Name == "" || d.Name == "PartA_PrivTags" {
				continue
			}
			e.Fields = append(e.Fields, Field{Name: d.Name, Value: fixMojibake(strings.TrimSpace(d.Value))})
		}
		out = append(out, e)
	}
	return out, nil
}

// Diagnostic says whether an event is one a diagnosis reads. The rest is
// WSL's chatter: messages relayed, proxy callbacks, and GuestTelemetry, which
// is seccomp notifications and was 80 of 137 events in a failed start.
func Diagnostic(e Event) bool {
	switch e.Name {
	case "Error", "FailedToStartVm", "CreateInstanceEnd", "UserVisibleError":
		return true
	case "GuestLog":
		return guestProblem.MatchString(e.Get("text")) && !guestNoise.MatchString(e.Get("text"))
	case "LxssException":
		return !benignException(e.Get("File"), e.Get("HRESULT"))
	case "VerboseLog", "LxssVerboseLog":
		// Only the ones carrying a failure, with the exception's own text.
		m := e.Get("message") + e.Get("Message")
		return strings.Contains(m, "Exception(") && (!strings.Contains(m, "HandleIO.cpp") || !strings.Contains(m, "80070006"))
	}
	return false
}

// The guest log of a cold start is the whole kernel boot, 300 lines and
// more. What a diagnosis reads in it is WSL's own errors (init and
// mini_init write "WSL (pid - name) ERROR: ..."), a systemd unit that
// failed, and the kernel giving up.
var (
	guestProblem = regexp.MustCompile(`\) ERROR: |\[FAILED\]|Kernel panic|Oops|BUG:|Out of memory|oom-kill|segfault|Call Trace`)
	// The GPU driver's failed ioctls come with every start, with or
	// without a GPU in use.
	guestNoise = regexp.MustCompile(`dxgk: dxgkio_`)
)

// benignException is the one exception wsl.exe records on every start that
// succeeds, as the relay closes: HandleIO.cpp, 0x80070006, the handle is
// invalid. Measured on 3.1.0 in a start that worked and one that did not.
func benignException(file, hr string) bool {
	return strings.HasSuffix(strings.TrimSpace(file), "HandleIO.cpp") && strings.EqualFold(strings.TrimSpace(hr), "0x80070006")
}

// Failed says whether the trace records a start that failed.
func Failed(events []Event) bool {
	for _, e := range events {
		if e.Name == "FailedToStartVm" || e.Name == "UserVisibleError" || (e.Name == "CreateInstanceEnd" && e.Get("success") == "0") {
			return true
		}
	}
	return false
}

// Settings returns the settings WSL applied to the VM, from CreateVmBegin
// or, when the start failed, FailedToStartVm: what the service actually read,
// not what a parser of .wslconfig expects it to have read.
func Settings(events []Event) []Field {
	for _, e := range events {
		if e.Name == "CreateVmBegin" || e.Name == "FailedToStartVm" {
			var out []Field
			for _, f := range e.Fields {
				switch f.Name {
				case "wslVersion", "vmId", "error":
					continue
				}
				out = append(out, f)
			}
			return out
		}
	}
	return nil
}

// buildPrefix is where Microsoft's build agent checks out the source; a file
// named in an event is easier to look up without it.
var buildPrefix = regexp.MustCompile(`[A-Za-z]:[/\\]__w[/\\]\d+[/\\]s[/\\]`)

// clean makes a value readable on one line: no build prefix, no padding, no
// line breaks.
func clean(v string) string {
	v = buildPrefix.ReplaceAllString(v, "")
	v = strings.Join(strings.Fields(v), " ")
	return v
}

// summary is the one line an event prints as, the fields that matter for it
// and nothing else.
func summary(e Event) string {
	pick := func(names ...string) string {
		var parts []string
		for _, n := range names {
			if v := clean(e.Get(n)); v != "" {
				parts = append(parts, n+"="+v)
			}
		}
		return strings.Join(parts, " ")
	}
	switch e.Name {
	case "GuestLog":
		return clean(e.Get("text"))
	case "Error":
		return fmt.Sprintf("%s:%s hr=%s %s", clean(e.Get("file")), clean(e.Get("linenumber")), clean(e.Get("hr")), clean(e.Get("message")))
	case "LxssException":
		return fmt.Sprintf("%s:%s HRESULT=%s %s", clean(e.Get("File")), clean(e.Get("Line number")), clean(e.Get("HRESULT")), clean(e.Get("Message")))
	case "CreateInstanceEnd":
		return pick("distroName", "success", "error", "errorContext", "CreationTimeMs")
	case "FailedToStartVm":
		return pick("error")
	case "UserVisibleError":
		return pick("ErrorCode")
	case "VerboseLog", "LxssVerboseLog":
		return clean(e.Get("message") + e.Get("Message"))
	}
	var parts []string
	for _, f := range e.Fields {
		parts = append(parts, f.Name+"="+clean(f.Value))
	}
	return strings.Join(parts, " ")
}

// Render writes the diagnostic events, one a line, then, when a start
// failed, the settings the VM was given. With all set it writes every event
// and the settings.
func Render(w io.Writer, events []Event, all bool, rules redact.Rules) {
	shown := 0
	var start time.Time
	for _, e := range events {
		if !all && !Diagnostic(e) {
			continue
		}
		if start.IsZero() {
			start = e.Time
		}
		at := ""
		if !e.Time.IsZero() {
			at = fmt.Sprintf("+%6.3fs  ", e.Time.Sub(start).Seconds())
		}
		fmt.Fprintln(w, redact.String(fmt.Sprintf("%s%-18s %s", at, e.Name, summary(e)), rules))
		shown++
	}
	if shown == 0 {
		fmt.Fprintln(w, "WSL recorded nothing a diagnosis reads: no error, no failed start, no guest log.")
		fmt.Fprintln(w, "A distribution that was already running is not started again: wsl --terminate it, and trace again.")
	}
	// The settings are for a start that failed: a long list, and only worth
	// reading when the question is why the VM would not come up.
	if s := Settings(events); len(s) > 0 && (all || Failed(events)) {
		fmt.Fprintln(w)
		fmt.Fprintln(w, "the VM was given:")
		for _, f := range s {
			fmt.Fprintln(w, redact.String("  "+f.Name+"="+clean(f.Value), rules))
		}
	}
}

// JSON is the events for --json, redacted. With all unset only the
// diagnostic ones, plus the settings.
func JSON(events []Event, all bool, rules redact.Rules) map[string]any {
	var list []Event
	for _, e := range events {
		if all || Diagnostic(e) {
			list = append(list, e)
		}
	}
	b, _ := json.Marshal(map[string]any{"events": list, "settings": Settings(events)})
	var out map[string]any
	_ = json.Unmarshal([]byte(redact.String(string(b), rules)), &out)
	if out == nil {
		out = map[string]any{}
	}
	if out["events"] == nil {
		out["events"] = []any{}
	}
	return out
}

// cp1252High is the Windows-1252 byte for each character it puts in 0x80 to
// 0x9F; the rest of its upper half is Latin-1, the character's own value.
var cp1252High = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87,
	'ˆ': 0x88, '‰': 0x89, 'Š': 0x8A, '‹': 0x8B, 'Œ': 0x8C, 'Ž': 0x8E,
	'‘': 0x91, '’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97,
	'˜': 0x98, '™': 0x99, 'š': 0x9A, '›': 0x9B, 'œ': 0x9C, 'ž': 0x9E, 'Ÿ': 0x9F,
}

// fixMojibake undoes one round of UTF-8 read as Windows-1252. The guest
// writes its log in UTF-8, and tracerpt decodes that field as the ANSI code
// page: systemd's "…" arrives as "â€¦". Measured on 3.1.0. Text that does not
// turn back into valid UTF-8 that way is left as it was.
func fixMojibake(s string) string {
	ascii := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return s
	}
	b := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r < 0x80:
			b = append(b, byte(r))
		case r >= 0xA0 && r <= 0xFF:
			b = append(b, byte(r))
		default:
			c, ok := cp1252High[r]
			if !ok {
				return s
			}
			b = append(b, c)
		}
	}
	if !utf8.Valid(b) {
		return s
	}
	return string(b)
}
