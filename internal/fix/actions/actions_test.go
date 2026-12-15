package actions

import (
	"strings"
	"testing"

	"github.com/wslkit/wslkit/internal/env"
	"github.com/wslkit/wslkit/internal/fix"
)

func TestUpdatePlanRecords(t *testing.T) {
	e := env.New("t")
	e.Runtime.Version = env.Ok("2.4.13.0", "test")
	p, err := Update{}.Plan(e, fix.Options{})
	if err != nil {
		t.Fatal(err)
	}
	rec := &fix.Recording{}
	if err := fix.Apply(p, rec); err != nil {
		t.Fatal(err)
	}
	if len(rec.Steps) != 1 || rec.Steps[0].Kind != "exec" || rec.Steps[0].Args[1] != "--update" {
		t.Fatalf("steps = %+v", rec.Steps)
	}
	if len(p.Rollback) == 0 || !strings.Contains(p.Rollback[0].Description, "2.4.13") {
		t.Fatalf("rollback should name the previous version: %+v", p.Rollback)
	}
	if !strings.Contains(fix.Describe(p), "wsl.exe --update") {
		t.Fatal("describe should show the command")
	}
}

// #145: from 3.1.0 a rate-limited wsl --update can raise a UAC prompt, or,
// with --pre-release, fail with WSL_E_GITHUB_RATE_LIMITED. Older runtimes do
// neither, so their plans must not say so.
func TestUpdatePlanRateLimit(t *testing.T) {
	warns := func(ver string, args ...string) string {
		e := env.New("t")
		e.Runtime.Version = env.Ok(ver, "test")
		p, err := Update{}.Plan(e, fix.Options{Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(p.Warnings, "\n")
	}
	if w := warns("3.1.0.0"); !strings.Contains(w, "UAC") || strings.Contains(w, "WSL_E_GITHUB_RATE_LIMITED") {
		t.Errorf("3.1.0: %q", w)
	}
	if w := warns("3.1.0.0", "--pre-release"); !strings.Contains(w, "WSL_E_GITHUB_RATE_LIMITED") || strings.Contains(w, "UAC") {
		t.Errorf("3.1.0 --pre-release: %q", w)
	}
	if w := warns("3.0.5.0"); strings.Contains(w, "UAC") || strings.Contains(w, "rate-limit") {
		t.Errorf("3.0.5: %q", w)
	}
}

func TestLookup(t *testing.T) {
	if _, ok := Lookup("UPDATE"); !ok {
		t.Fatal("case-insensitive lookup")
	}
	if _, ok := Lookup("nope"); ok {
		t.Fatal("unknown id should fail")
	}
}
