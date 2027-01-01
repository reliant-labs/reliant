// File: internal/cli/lint/lint_graph.go
//
// graph — `forge lint --graph` (composition graph PR 5). The whole-graph
// checks generate cannot make one node at a time: every component and
// provider reachable from some root, and every listener's services in the
// audience of its chain's authenticator. The engine is
// codegen.LintGraph, which judges the graph exactly as `forge generate`
// assembles it; this file renders it. Errors gate: in graph mode they are
// what the boot-time RequireComplete gate used to catch.
//
// Severity is the analyzer's, re-graded by forge.yaml's `lint.rules` — the
// same dial every forge rule answers to — so a project adopting roots one at
// a time sets `lint.rules: {forge-graph-unreachable: warn}` until the last
// root is declared, then deletes the line.
//
// A project on the legacy composition has no graph and gets no finding. One
// adopting roots beside it (`//forge:root … adopt`) has its adopted roots
// judged, and the lane says that the legacy composition was not. Those
// findings keep their rule IDs and carry the rollout key
// ruleGraphAdoptedRoots: the rules have gated graph-mode projects for long,
// but a project mid-adoption meets them for the first time.

package lint

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
)

// ruleGraphAdoptedRoots is the rollout key of every finding on roots adopted
// beside a legacy composition (lint_rollout.go, "Passes with no rule ID of
// their own"): it warns first there, and lint.rules can name it.
const ruleGraphAdoptedRoots = "forge-graph-adopted-roots"

// collectGraphJSON maps graph findings onto the JSON contract; an error
// finding gates. lint.rules grades them in the outcome engine, as it does
// every lane's (lint_rules.go).
func collectGraphJSON(projectDir string, _ *config.ProjectConfig) ([]lintJSONFinding, error) {
	res, err := codegen.LintGraph(projectDir)
	if err != nil {
		return nil, fmt.Errorf("graph lint failed: %w", err)
	}
	out := make([]lintJSONFinding, 0, len(res.Findings)+1)
	for _, f := range res.Findings {
		sev := lintSevWarning
		if f.Error {
			sev = lintSevError
		}
		out = append(out, lintJSONFinding{File: f.File, Line: f.Line, Severity: sev, Rule: f.Rule, Message: f.Message, FixHint: f.Fix})
	}
	if res.Mode == codegen.CompositionMixed {
		out = tagRollout(out, ruleGraphAdoptedRoots)
		out = append(out, ranNote(mixedGraphNote(res.Roots)))
	}
	return out, nil
}

// mixedGraphNote says what the lane judged in a project adopting roots one
// at a time: a clean run there says nothing about the legacy composition.
func mixedGraphNote(roots []string) string {
	judged := "the adopted roots"
	if len(roots) > 0 {
		judged += " (" + strings.Join(roots, ", ") + ")"
	}
	return "judged " + judged + " only: the legacy Infra / NewComponents composition beside them is not judged"
}
