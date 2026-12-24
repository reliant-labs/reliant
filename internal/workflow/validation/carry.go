// Copyright (c) 2026 Reliant Labs
package validation

import (
	"fmt"
	"regexp"
	"sort"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// Activation carry (runtime/activation_carry.go): a workflow's `carry:` map
// is evaluated once when a run ends, in a finally handler's scope plus
// `previous`, and the activation's next run reads it as previous.carry.<key>.

// MaxCarryKeys caps a workflow's carry keys.
const MaxCarryKeys = 50

var (
	carryKeyPattern     = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,63}$`)
	carryVersionPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
)

// validateCarry checks carry's shape: at most MaxCarryKeys keys, each a
// lower-case identifier with a template; carry_version only with carry; and
// warns when the workflow does not run one run at a time, since an
// overlapping run's save is refused.
func validateCarry(wf *reliantv1.Workflow, result *Result) {
	carry := wf.GetCarry()
	if v := wf.GetCarryVersion(); v != "" {
		if len(carry) == 0 {
			result.AddErrorWithSuggestion(CategoryStructure, nil, "carry_version", "carry_version names carry's shape, but the workflow declares no carry",
				"declare carry: with the keys to remember, or remove carry_version")
		}
		if !carryVersionPattern.MatchString(v) {
			result.AddError(CategoryStructure, nil, "carry_version", "carry_version is 1 to 64 letters, digits, dots, dashes or underscores")
		}
	}
	if len(carry) == 0 {
		return
	}
	if len(carry) > MaxCarryKeys {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "carry", fmt.Sprintf("carry declares %d keys; at most %d", len(carry), MaxCarryKeys),
			"carry holds ids, cursors, counters and decisions; keep sets and history in a table the workflow writes")
	}
	keys := make([]string, 0, len(carry))
	for k := range carry {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if !carryKeyPattern.MatchString(k) {
			result.AddError(CategoryStructure, []string{"carry"}, k, "a carry key is a lower-case identifier: a-z, 0-9 and _, starting with a letter or _, at most 64 characters")
		}
		if carry[k] == "" {
			result.AddErrorWithSuggestion(CategoryStructure, []string{"carry"}, k, "a carry key needs a template",
				"e.g. {{ nodes.?pick.?cursor.orValue(previous.?carry.?cursor.orValue('')) }}")
		}
	}
	if wf.GetConcurrency().GetMaxRunning() != 1 {
		result.AddWarning(CategoryStructure, nil, "concurrency",
			"the workflow carries state between runs but may run several at once: when two runs of an activation overlap, the one that ends second has its carry refused. Set concurrency: {max_running: 1} to run one at a time")
	}
}

// validateCarryCEL compiles each carry template in the scope it is
// evaluated in when the run ends: the root graph's types, `run`, `failure`
// and `previous`, with no node guaranteed to have run (the run may have
// failed or been cancelled anywhere), so a node read is guarded.
func validateCarryCEL(wf *reliantv1.Workflow, mainCtx *WorkflowTypeContext, result *Result) {
	carry := wf.GetCarry()
	if len(carry) == 0 || mainCtx == nil {
		return
	}
	ctx := *mainCtx
	scope := newWorkflowScope(wf, []string{wf.GetName()}, &ctx, nil)
	// After newWorkflowScope, which computes it: nothing is guaranteed.
	ctx.GuaranteedAtCompletion = map[string]bool{}
	scope.root, scope.run, scope.failure, scope.previous = true, true, true, true
	env, typeCtx, err := scope.env(siteNodeResolution, false, nil, nil)
	if err != nil {
		scope.reportEnvError(err, result)
		return
	}
	keys := make([]string, 0, len(carry))
	for k := range carry {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		raw := carry[k]
		path := []string{wf.GetName(), "carry", k}
		if !containsTemplate(raw) {
			continue
		}
		for _, match := range extractTemplateExpressions(raw) {
			if match.Expr == "" {
				continue
			}
			validateInputPropertyAccess(match.Expr, path, typeCtx, result)
			validateCELExpressionWithCompilationAndSchema(match.Expr, rewriteNodesAccess(match.Expr, scope.nodeIDs), path, env, scope.schema, typeCtx, result)
			validateGuardedAccess(match.Expr, path, &nodeOrderScope{completion: true}, typeCtx, result)
		}
	}
}

// previousRisk is the risk of an unguarded read of `previous`: any field of
// it is absent on an activation's first run, after a reset or a
// carry_version change, and in a run no activation started; a carry key is
// absent when the run that saved it declared another set.
func previousRisk(segs []string) []accessRisk {
	if len(segs) < 2 {
		return nil
	}
	path := segs[:2]
	if segs[1] == "carry" && len(segs) >= 3 {
		path = segs[:3]
	}
	display := pathKey(path)
	return []accessRisk{{
		path: append([]string{}, path...), kind: riskAbsent, severity: SeverityError, category: CategoryCELSemantic,
		message: fmt.Sprintf(
			"%s is absent on an activation's first run, after a person resets its carry or carry_version changes, and in a run no activation started, so this read fails with \"no such key\"",
			display),
		suggestion: fmt.Sprintf("guard the read: previous.?%s.orValue(<default>)", joinOptional(path[1:])),
	}}
}

// joinOptional is segs joined as an optional-field chain: carry.?cursor.
func joinOptional(segs []string) string {
	out := ""
	for i, s := range segs {
		if i > 0 {
			out += ".?"
		}
		out += s
	}
	return out
}
