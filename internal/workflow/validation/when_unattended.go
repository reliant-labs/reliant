// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"strings"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// validateApprovalNode checks an approval node's when_unattended and timeout
// (validateWhenUnattended).
func validateApprovalNode(node *reliantv1.Node, nodePath []string, result *Result) {
	args := node.GetApproval()
	if args == nil {
		return
	}
	validateWhenUnattended(args.GetWhenUnattended(), args.GetTimeout(), nodePath, result)
}

// validateWhenUnattended checks a human gate's when_unattended and timeout:
// when_unattended is resolve or wait, and wait needs a timeout of at most
// model.MaxUnattendedWait, because the run holds its max_running slot while
// it waits for a person who may never come. Only literals are judged here; a
// templated value is capped when the node runs.
//
// A timeout the runtime cannot parse silently waits the gate's default, so it
// is an error for a gate that waits unattended (whose bound is the point) and
// a warning otherwise (an error there would refuse definitions that load
// today).
func validateWhenUnattended(whenUnattended, timeout *reliantv1.CelString, nodePath []string, result *Result) {
	wait := false
	if model.CelStringIsSet(whenUnattended) && !model.CelStringIsExpr(whenUnattended) {
		switch v := strings.TrimSpace(model.CelStringValue(whenUnattended)); v {
		case "", model.WhenUnattendedResolve:
		case model.WhenUnattendedWait:
			wait = true
		default:
			result.AddError(CategoryStructure, nodePath, "when_unattended",
				fmt.Sprintf("when_unattended %q is not one of resolve, wait", v))
		}
	}
	templated := model.CelStringIsExpr(whenUnattended)

	if !model.CelStringIsSet(timeout) {
		if wait || templated {
			result.AddErrorWithSuggestion(CategoryStructure, nodePath, "timeout",
				"when_unattended: wait needs a timeout: an automation's run holds its max_running slot while it waits for a person who may never come",
				"timeout: 24h   # at most 168h (7 days); when it runs out the gate resolves not approved")
		}
		return
	}
	if model.CelStringIsExpr(timeout) {
		return
	}
	raw := strings.TrimSpace(model.CelStringValue(timeout))
	d, err := time.ParseDuration(raw)
	if err != nil {
		msg := fmt.Sprintf("invalid duration %q: %v; the gate would wait its default instead", raw, err)
		if wait {
			result.AddErrorWithSuggestion(CategoryStructure, nodePath, "timeout", msg, "use a Go duration: 30m, 24h, 72h")
		} else {
			result.AddWarning(CategoryStructure, nodePath, "timeout", msg)
		}
		return
	}
	if wait || templated {
		if err := model.UnattendedWaitTimeoutError(d); err != nil {
			result.AddErrorWithSuggestion(CategoryStructure, nodePath, "timeout", err.Error(),
				"timeout: 72h")
		}
	}
}
