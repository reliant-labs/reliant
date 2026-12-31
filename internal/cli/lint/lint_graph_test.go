package lint

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
)

// Graph findings answer to forge.yaml's lint.rules like every forge rule —
// through the outcome engine's one grading pass — so a project declaring its
// roots one at a time can hold the unreachable rule at warn until the last
// root lands.
func TestGraphFindings_LintRulesSetTheSeverity(t *testing.T) {
	findings := func() []lintJSONFinding {
		return []lintJSONFinding{
			{Rule: codegen.GraphRuleUnreachable, Severity: lintSevError, File: "internal/handlers/alpha", Message: "unreached"},
			{Rule: codegen.GraphRuleAudience, Severity: lintSevError, File: "internal/app/providers.go", Message: "audience"},
			{Rule: codegen.GraphRuleUnreachable, Severity: lintSevWarning, File: "internal/blobstore", Message: "pending"},
		}
	}
	grade := func(rules map[string]string) (string, bool) {
		got, gated := gradeLane(config.LintConfig{Rules: rules}.EffectiveRules(), findings(), true)
		var out []string
		for _, f := range got {
			sev := "warn"
			if f.Severity == lintSevError {
				sev = "error"
			}
			out = append(out, f.Message+"/"+sev)
		}
		return strings.Join(out, ", "), gated
	}
	cases := []struct {
		name      string
		rules     map[string]string
		want      string
		wantGated bool
	}{
		{"default: the analyzer's severity", nil, "unreached/error, audience/error, pending/warn", true},
		{"warn stops the gate", map[string]string{"forge-graph-unreachable": "warn", "forge-graph-audience": "warn"}, "unreached/warn, audience/warn, pending/warn", false},
		{"rule ids are case-insensitive", map[string]string{"Forge-Graph-Unreachable": "warn"}, "unreached/warn, audience/error, pending/warn", true},
		{"off drops the finding", map[string]string{"forge-graph-unreachable": "off"}, "audience/error", true},
		{"error raises a warning", map[string]string{"forge-graph-unreachable": "error"}, "unreached/error, audience/error, pending/error", true},
		{"an exact id beats the wildcard", map[string]string{"*": "warn", "forge-graph-audience": "error"}, "unreached/warn, audience/error, pending/warn", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, gated := grade(tc.rules)
			if got != tc.want || gated != tc.wantGated {
				t.Fatalf("got  %s gated=%v\nwant %s gated=%v", got, gated, tc.want, tc.wantGated)
			}
		})
	}
}

// Judging the roots a legacy project adopted is new, so an error there warns
// through the release that ships it and gates from the next minor. The same
// rule in a graph-mode project gates as it always did, and naming the rule in
// lint.rules decides at any pin.
func TestGraphFindings_AdoptedRootsWarnFirst(t *testing.T) {
	ro, ok := lintRollouts[ruleGraphAdoptedRoots]
	if !ok || ro.GatesFrom == "" {
		t.Fatalf("%s declares no warning window: %+v", ruleGraphAdoptedRoots, ro)
	}
	audience := []lintJSONFinding{{Rule: codegen.GraphRuleAudience, Severity: lintSevError, File: "internal/app/listener.go", Message: "audience"}}
	adopted := tagRollout(audience, ruleGraphAdoptedRoots)
	for name, tc := range map[string]struct {
		findings []lintJSONFinding
		pin      string
		rules    map[string]string
		gated    bool
		graced   bool
	}{
		"adopted, at the release that ships it": {adopted, ro.IntroducedIn, nil, false, true},
		"adopted, at the release that gates":    {adopted, ro.GatesFrom, nil, true, false},
		"graph mode":                            {audience, ro.IntroducedIn, nil, true, false},
		"adopted, the rule dialled to error":    {adopted, ro.IntroducedIn, map[string]string{codegen.GraphRuleAudience: "error"}, true, false},
		"adopted, the rule dialled to warn":     {adopted, ro.GatesFrom, map[string]string{codegen.GraphRuleAudience: "warn"}, false, false},
		"adopted, the key dialled to warn":      {adopted, ro.GatesFrom, map[string]string{ruleGraphAdoptedRoots: "warn"}, false, false},
	} {
		got, gated := gradeProjectLane(pinnedCfg(tc.pin, tc.rules), tc.findings, true)
		if len(got) != 1 || gated != tc.gated || anyErrorFinding(got) != tc.gated || (got[0].Grace != nil) != tc.graced {
			t.Errorf("%s: gated=%v findings=%+v, want gated=%v graced=%v", name, gated, got, tc.gated, tc.graced)
		}
	}
}
