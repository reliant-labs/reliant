// Copyright (c) 2025 Reliant Labs
package closuredigest

import (
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// WalkNodes calls fn for every node of wf, inline bodies, on_failure and
// finally included, with its dotted path.
func WalkNodes(wf *reliantv1.Workflow, fn func(path string, node *reliantv1.Node)) {
	var walk func(w *reliantv1.Workflow, prefix string)
	walk = func(w *reliantv1.Workflow, prefix string) {
		if w == nil {
			return
		}
		for _, node := range w.GetNodes() {
			path := prefix + node.GetId()
			fn(path, node)
			walk(node.GetWorkflow().GetInline(), path+".")
			walk(node.GetLoop().GetInline(), path+".")
		}
		walk(w.GetOnFailure(), prefix+"on_failure.")
		walk(w.GetFinally(), prefix+"finally.")
	}
	walk(wf, "")
}

// Site is one place a definition names another workflow.
type Site struct {
	// Node is the dotted path of the node that names it.
	Node string
	// Ref is the ref as written.
	Ref string
	// Expr is true when the ref is built at run time (a CEL expression, or
	// a template): it names no workflow until the run resolves it.
	Expr bool
}

// RefSites is every ref in wf: a workflow node's, a loop's, and each router
// candidate's, in inline bodies, on_failure and finally too.
func RefSites(wf *reliantv1.Workflow) []Site {
	var sites []Site
	celRef := func(path string, ref *reliantv1.CelString) {
		if !model.CelStringIsSet(ref) {
			return
		}
		raw := model.CelStringRaw(ref)
		sites = append(sites, Site{Node: path, Ref: raw, Expr: model.CelStringIsExpr(ref) || strings.Contains(raw, "{{")})
	}
	WalkNodes(wf, func(path string, node *reliantv1.Node) {
		celRef(path, node.GetWorkflow().GetRef())
		celRef(path, node.GetLoop().GetRef())
		for _, candidate := range node.GetRouter().GetWorkflows() {
			if ref := candidate.GetRef(); ref != "" {
				sites = append(sites, Site{Node: path, Ref: ref, Expr: strings.Contains(ref, "{{")})
			}
		}
	})
	return sites
}
