// Package wslconfig parses .wslconfig / wsl.conf INI text while keeping line
// numbers and raw text, so lint findings and the wslconfig fix can point at
// exact lines. Lint rules live in lint.go.
package wslconfig

import (
	"bufio"
	"strings"
)

type Entry struct {
	Section string
	Key     string
	Value   string
	Line    int    // 1-based
	Raw     string // original line
}

type Config struct {
	Entries  []Entry
	Sections []string       // in order of first appearance, lower-cased
	Lines    []string       // raw lines, for rewrites
	Problems []ParseProblem // lines that are neither blank, comment, section nor key=value
}

type ParseProblem struct {
	Line int
	Raw  string
	Msg  string
}

// Parse never fails; malformed lines are recorded in Problems.
func Parse(text string) *Config {
	c := &Config{}
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	section := ""
	seen := map[string]bool{}
	n := 0
	for sc.Scan() {
		n++
		raw := sc.Text()
		c.Lines = append(c.Lines, raw)
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			end := strings.Index(line, "]")
			if end < 0 {
				c.Problems = append(c.Problems, ParseProblem{n, raw, "unterminated section header"})
				continue
			}
			section = strings.ToLower(strings.TrimSpace(line[1:end]))
			if !seen[section] {
				seen[section] = true
				c.Sections = append(c.Sections, section)
			}
			continue
		}
		eq := strings.Index(line, "=")
		if eq < 0 {
			c.Problems = append(c.Problems, ParseProblem{n, raw, "expected key=value"})
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		// Strip trailing inline comment only when preceded by whitespace.
		if i := strings.Index(val, " #"); i >= 0 {
			val = strings.TrimSpace(val[:i])
		}
		val = strings.Trim(val, `"`)
		c.Entries = append(c.Entries, Entry{Section: section, Key: key, Value: val, Line: n, Raw: raw})
	}
	return c
}

// Get returns the last value for section/key (case-insensitive), like WSL does.
func (c *Config) Get(section, key string) (string, bool) {
	var out string
	found := false
	for _, e := range c.Entries {
		if strings.EqualFold(e.Section, section) && strings.EqualFold(e.Key, key) {
			out, found = e.Value, true
		}
	}
	return out, found
}

// ParseSize parses WSL size values: bytes by default, or with KB/MB/GB/TB suffix.
func ParseSize(s string) (uint64, bool) {
	s = strings.TrimSpace(strings.ToUpper(s))
	mult := uint64(1)
	for _, suf := range []struct {
		s string
		m uint64
	}{{"TB", 1 << 40}, {"GB", 1 << 30}, {"MB", 1 << 20}, {"KB", 1 << 10}, {"B", 1}} {
		if strings.HasSuffix(s, suf.s) {
			s = strings.TrimSuffix(s, suf.s)
			mult = suf.m
			break
		}
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	var n uint64
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, false
		}
		n = n*10 + uint64(ch-'0')
		if n > 1<<50 {
			return 0, false
		}
	}
	return n * mult, true
}

// ParseBool accepts true/false/1/0/yes/no, case-insensitively.
func ParseBool(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	}
	return false, false
}

// NetworkingMode works out which networking mode WSL will use.
//
// The rule is WSL's own (WslCoreConfig.cpp, wslpolicies.h at 3.1.0). The
// DefaultNetworkingMode policy is a DWORD in WSL's NetworkingMode enum, and
// only a default: it applies when .wslconfig does not set the mode, and wins
// over .wslconfig only when AllowNetworkingModeUserSetting is 0, and even then
// not over none. Bridged (2), an unknown number or a value that is not a DWORD
// leaves the default at NAT. [experimental] is where the key lived before it
// was promoted to [wsl2], so a machine configured a year ago still has it
// there.
//
// defaultMode and allowUser are the policy values as the collector renders
// them, DWORDs in decimal; "" when absent. explicit says .wslconfig sets the
// mode, fromPolicy that the mode WSL uses came from the policy.
//
// It lives here, in the parser, because both the doctor's networking check and
// the proxy command have to answer the same question and must not answer it
// differently.
func NetworkingMode(cfgText, defaultMode, allowUser string) (mode string, explicit bool, fromPolicy bool) {
	policyMode, policySet := PolicyNetworkingMode(defaultMode)
	mode = policyMode
	if cfgText != "" {
		cfg := Parse(cfgText)
		if v, ok := cfg.Get("wsl2", "networkingMode"); ok {
			mode, explicit = strings.ToLower(strings.TrimSpace(v)), true
		} else if v, ok := cfg.Get("experimental", "networkingMode"); ok {
			mode, explicit = strings.ToLower(strings.TrimSpace(v)), true
		}
	}
	if !explicit {
		return mode, false, policySet
	}
	if strings.TrimSpace(allowUser) == "0" && mode != "none" && mode != policyMode {
		return policyMode, true, true
	}
	return mode, true, false
}

// PolicyNetworkingMode reads a DefaultNetworkingMode policy value. ok is false
// when it is absent or WSL would ignore it, which leaves the default at NAT.
func PolicyNetworkingMode(v string) (mode string, ok bool) {
	switch strings.TrimSpace(v) {
	case "0":
		return "none", true
	case "1":
		return "nat", true
	case "3":
		return "mirrored", true
	case "4":
		return "consomme", true
	}
	return "nat", false
}
