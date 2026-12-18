// Copyright (c) 2026 Reliant Labs
package validation

import (
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/memory/mempolicy"
)

// validateMemoryPolicy checks the declared `memory:`: valid namespace names,
// at most mempolicy.MaxReadNamespaces read, and read containing write. The
// YAML parser reads its shape; this holds proto and builder callers to the
// same rules.
func validateMemoryPolicy(wf *reliantv1.Workflow, result *Result) {
	// An inline body is part of its workflow: a sub-workflow body shares its
	// inputs, so a `memory:` there could not take effect. Say so rather than
	// ignore it.
	walkNodeTimeouts(wf.GetNodes(), []string{wf.GetName(), "nodes"}, func(node *reliantv1.Node, path []string) {
		inline := node.GetWorkflow().GetInline()
		if inline == nil {
			inline = node.GetLoop().GetInline()
		}
		if inline.GetMemory() != nil {
			result.AddErrorWithSuggestion(CategoryStructure, path, "inline.memory",
				"memory: on an inline body has no effect: the body runs under its workflow's memory",
				"declare memory: at the top of the workflow, or move the body into its own workflow and run it by ref")
		}
	})
	m := wf.GetMemory()
	if m == nil {
		return
	}
	if m.GetNamespace() == "" && m.GetWrite() == "" && len(m.GetRead()) == 0 {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "memory",
			"memory declares no namespace",
			"name one, e.g. memory: {namespace: gtm}, or remove memory: to use general")
		return
	}
	if _, err := mempolicy.ResolvePolicy(mempolicy.PolicySpec{Namespace: m.GetNamespace(), Read: m.GetRead(), Write: m.GetWrite()}); err != nil {
		result.AddErrorWithSuggestion(CategoryStructure, nil, "memory", err.Error(),
			"namespace names are lowercase letters, digits and '-', starting with a letter (at most 32); read must contain write")
	}
}
