// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// askQuestionMaxKeyLen bounds an async ask_question's key (the runtime's
// bound, handlers.MaxAsyncQuestionKeyLen).
const askQuestionMaxKeyLen = 256

// validateAskQuestionNode checks an ask_question node's async args: mode is
// ask, get or withdraw; on_answer is record or continue; get and withdraw
// need a key; key, withdraw_reason and on_answer mean something only with
// async; timeout and when_unattended only without it
// (validateWhenUnattended). Only literals are judged here; a templated mode,
// key or on_answer is checked when the node runs.
func validateAskQuestionNode(node *reliantv1.Node, nodePath []string, result *Result) {
	args := node.GetAskQuestion()
	if args == nil {
		return
	}
	async := args.GetAsync()
	asyncLiteralFalse := !model.CelBoolIsExpr(async) && !model.CelBoolValue(async)

	// timeout and when_unattended bound a wait, and an async question never
	// waits.
	if askQuestionIsAsync(node) {
		for _, f := range []struct {
			field string
			set   bool
		}{
			{"timeout", model.CelStringIsSet(args.GetTimeout())},
			{"when_unattended", model.CelStringIsSet(args.GetWhenUnattended())},
		} {
			if f.set {
				result.AddErrorWithSuggestion(CategoryStructure, nodePath, f.field,
					f.field+" applies only to a waiting ask_question; an async one never waits (it works in an automation's run as it is)",
					"remove it, or drop async: true to wait for the answer")
			}
		}
	} else {
		validateWhenUnattended(args.GetWhenUnattended(), args.GetTimeout(), nodePath, result)
	}

	hasKey := model.CelStringIsSet(args.GetKey())
	mode := ""
	if model.CelStringIsSet(args.GetMode()) && !model.CelStringIsExpr(args.GetMode()) {
		mode = strings.TrimSpace(model.CelStringValue(args.GetMode()))
		switch mode {
		case "", "ask", "get", "withdraw":
		default:
			result.AddError(CategoryStructure, nodePath, "mode",
				fmt.Sprintf("mode %q is not one of ask, get, withdraw", mode))
		}
	}

	onAnswer := ""
	if model.CelStringIsSet(args.GetOnAnswer()) && !model.CelStringIsExpr(args.GetOnAnswer()) {
		onAnswer = strings.TrimSpace(model.CelStringValue(args.GetOnAnswer()))
		switch onAnswer {
		case "", "record", "continue":
		default:
			result.AddError(CategoryStructure, nodePath, "on_answer",
				fmt.Sprintf("on_answer %q is not one of record, continue", onAnswer))
		}
	}

	if asyncLiteralFalse {
		for _, f := range []struct {
			field string
			set   bool
		}{
			{"key", hasKey},
			{"mode", model.CelStringIsSet(args.GetMode())},
			{"withdraw_reason", model.CelStringIsSet(args.GetWithdrawReason())},
			{"on_answer", model.CelStringIsSet(args.GetOnAnswer())},
		} {
			if f.set {
				result.AddErrorWithSuggestion(CategoryStructure, nodePath, f.field,
					f.field+" applies only to an async ask_question", "async: true")
			}
		}
		return
	}

	if (mode == "get" || mode == "withdraw") && !hasKey {
		result.AddErrorWithSuggestion(CategoryStructure, nodePath, "key",
			fmt.Sprintf("mode %s finds the question by its key, and this node has none", mode),
			`key: "pr:{{ inputs.repo }}#{{ inputs.pr }}:review"`)
	}
	if hasKey && !model.CelStringIsExpr(args.GetKey()) {
		key := strings.TrimSpace(model.CelStringValue(args.GetKey()))
		if len(key) > askQuestionMaxKeyLen {
			result.AddError(CategoryStructure, nodePath, "key",
				fmt.Sprintf("key is %d characters; at most %d", len(key), askQuestionMaxKeyLen))
		}
	}
	if (mode == "get" || mode == "withdraw") && model.CelStringIsSet(args.GetOnAnswer()) {
		result.AddWarning(CategoryStructure, nodePath, "on_answer",
			"on_answer is fixed when the question is posted (mode ask); mode "+mode+" posts none")
	}
	if mode != "" && mode != "withdraw" && model.CelStringIsSet(args.GetWithdrawReason()) {
		result.AddWarning(CategoryStructure, nodePath, "withdraw_reason",
			"withdraw_reason is read only with mode withdraw")
	}
}

// askQuestionIsAsync reports whether node is an ask_question that never
// waits: its async is a literal true. A templated async may wait.
func askQuestionIsAsync(node *reliantv1.Node) bool {
	args := node.GetAskQuestion()
	if args == nil {
		return false
	}
	return !model.CelBoolIsExpr(args.GetAsync()) && model.CelBoolValue(args.GetAsync())
}
