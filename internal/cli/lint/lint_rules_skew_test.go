package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/forgecompat"
)

// withRunningForge stands in a forge of version and commit for the test, and
// answers headIsAncestorOf with atHead, recording the revision it was asked
// about.
func withRunningForge(t *testing.T, version, commit string, atHead bool) *string {
	t.Helper()
	oldRun, oldHead := runningForge, headIsAncestorOf
	t.Cleanup(func() { runningForge, headIsAncestorOf = oldRun, oldHead })
	asked := new(string)
	runningForge = func() (string, string) { return version, commit }
	headIsAncestorOf = func(_, rev string) bool { *asked = rev; return atHead }
	return asked
}

// forgeRepoCfg is forge's own forge.yaml, loaded from a directory so the
// config knows where its checkout is.
func forgeRepoCfg(t *testing.T, rules map[string]string) *config.ProjectConfig {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("name: forge\nmodule_path: " + forgecompat.ModulePath + "\nforge_version: v0.1.27\nlint:\n  rules:\n")
	for k, v := range rules {
		b.WriteString("    " + k + ": " + v + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, config.ProjectConfigFile), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadProjectDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func pinnedRulesCfg(pin string, rules map[string]string) *config.ProjectConfig {
	cfg := rulesCfg(rules)
	cfg.ModulePath, cfg.ForgeVersion = "example.com/app", pin
	return cfg
}

// The F3 case: forge's own forge.yaml dials a rule that landed on main after
// the forge Reliant embeds was cut. That forge warns, naming itself and the
// build that grades the entry; a build of the checkout still fails a key no
// rule has.
func TestLintRulesUnknownKeyInForgeCheckout(t *testing.T) {
	const embedded = "v1.33.1-0.20261210101129-ec6a1009e4c7"
	asked := withRunningForge(t, embedded, "", false)
	// This forge knows quarantine-overdue; a key it does not know stands in
	// for it.
	o := lintRulesOutcome(forgeRepoCfg(t, map[string]string{"rule-from-a-newer-forge": "warn"}))
	if !o.ran || o.gated || len(o.findings) != 1 {
		t.Fatalf("a rule newer than this forge must warn, not gate: ran=%v gated=%v %+v", o.ran, o.gated, o.findings)
	}
	f := o.findings[0]
	if f.Severity != lintSevWarning || !strings.Contains(f.Message, embedded) || !strings.Contains(f.FixHint, "go run ./cmd/forge lint") {
		t.Errorf("want a warning naming %s and the checkout's build, got %+v", embedded, f)
	}
	if *asked != "ec6a1009e4c7" {
		t.Errorf("the checkout must be asked about the pseudo-version's commit, got %q", *asked)
	}

	// A build of the checked-out commit knows every rule its forge.yaml can
	// name: an unknown key there is a typo.
	withRunningForge(t, "v1.36.1-0.20261217000000-55c1e8820aaa", "55c1e8820aaabbbbccccddddeeeeffff00001111", true)
	o = lintRulesOutcome(forgeRepoCfg(t, map[string]string{"quarantine-overdeu": "warn"}))
	if !o.gated || len(o.findings) != 1 || o.findings[0].Severity != lintSevError {
		t.Fatalf("a build of the checkout must fail an unknown key, got gated=%v %+v", o.gated, o.findings)
	}
	if f := o.findings[0]; !strings.Contains(f.Message, "v1.36.1-0.20261217000000-55c1e8820aaa") || !strings.Contains(f.FixHint, `did you mean "quarantine-overdue"`) {
		t.Errorf("the error must name this forge and the nearest rule, got %+v", f)
	}
}

// Outside forge's repository the pin decides: an unknown key warns only for
// a forge older than forge_version (reached with --allow-version-skew; the
// hand-off runs the pinned forge otherwise).
func TestLintRulesUnknownKeyAgainstThePin(t *testing.T) {
	for _, c := range []struct {
		name, running, pin string
		warns              bool
	}{
		{"a pseudo-version before the pin", "v1.33.1-0.20261210101129-ec6a1009e4c7", "v1.36.0", true},
		{"a release before the pin", "v1.35.2", "v1.36.0", true},
		{"the pinned release", "v1.36.0", "v1.36.0", false},
		{"the pinned pseudo-version", "v1.36.1-0.20261216235309-54d1f32a3a2c", "v1.36.1-0.20261216235309-54d1f32a3a2c", false},
		{"a newer pseudo-version in the same patch", "v1.36.1-0.20261217000000-55c1e8820aaa", "v1.36.1-0.20261216235309-54d1f32a3a2c", false},
		{"an older pseudo-version in the same patch", "v1.36.1-0.20261216235309-54d1f32a3a2c", "v1.36.1-0.20261217000000-55c1e8820aaa", true},
		{"a pseudo-version pin without a prefix", "v1.36.1-0.20261216235309-54d1f32a3a2c", " 1.36.1-0.20261216235309-54d1f32a3a2c ", false},
		{"a forge after the pin", "v1.37.0", "v1.36.0", false},
		{"a build that names no version", "dev", "v1.36.0", false},
		{"no pin", "v1.33.0", "", false},
		{"invalid pin", "v1.33.0", "invalid", false},
		{"sentinel pin", "v0.0.0-dev", "v0.0.0", false},
		{"sentinel pin without a prefix", "v0.0.0-dev", " 0.0.0 ", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			withRunningForge(t, c.running, "", false)
			o := lintRulesOutcome(pinnedRulesCfg(c.pin, map[string]string{"some-new-rule": "warn", "forge-frontend-typecheck": "warn"}))
			var unknown, owned *lintJSONFinding
			for i, f := range o.findings {
				switch {
				case strings.Contains(f.Message, `"some-new-rule"`):
					unknown = &o.findings[i]
				case strings.Contains(f.Message, `"forge-frontend-typecheck"`):
					owned = &o.findings[i]
				}
			}
			if unknown == nil || owned == nil {
				t.Fatalf("want a finding per key, got %+v", o.findings)
			}
			wantSeverity := lintSevError
			if c.warns {
				wantSeverity = lintSevWarning
			}
			if unknown.Severity != wantSeverity {
				t.Errorf("unknown key: severity=%s, want %s: %+v", unknown.Severity, wantSeverity, *unknown)
			}
			if !strings.Contains(unknown.Message, c.running) {
				t.Errorf("the finding must name the running forge %s: %q", c.running, unknown.Message)
			}
			if c.warns && !strings.Contains(unknown.FixHint, "go run "+forgecompat.ModulePath+"/cmd/forge@"+c.pin+" lint") {
				t.Errorf("the warning must say how to run the pinned forge: %q", unknown.FixHint)
			}
			// A key another dial owns is wrong in this forge whatever forge.yaml targets.
			if owned.Severity != lintSevError || !o.gated {
				t.Errorf("a key no forge grades must still fail the run: gated=%v %+v", o.gated, *owned)
			}
		})
	}
}
