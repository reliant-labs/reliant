// Copyright (c) 2025 Reliant Labs
package lint

import (
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/validation"
)

// templateSyntaxFindings reports every template and CEL expression that does
// not parse, as validation finds them, as template-syntax errors. The other
// rules read a definition's behaviour; a definition whose expressions do not
// compile has none to read, so it must never lint clean. The findings cannot
// be allowed: there is no reason a template that does not parse is fine.
func templateSyntaxFindings(wf *reliantv1.Workflow) []Finding {
	var out []Finding
	for _, e := range validation.TemplateSyntaxErrors(wf) {
		node, where := validationLocation(e.Path)
		msg := e.Message
		if where != "" {
			msg = where + ": " + msg
		}
		out = append(out, Finding{Rule: RuleTemplateSyntax, Severity: SeverityError, Node: node, Message: msg, Fix: e.Suggestion, Docs: docsFor(RuleTemplateSyntax)})
	}
	return out
}

// validationLocation turns a validation path ([workflow, "nodes", "[2](plan)",
// "args", "prompt"]) into lint's node path ("plan", "loop.body",
// "on_failure.notify"; "" for the workflow itself) and the field inside the
// innermost node ("args.prompt").
func validationLocation(path []string) (node, where string) {
	var nodes []string
	rest := min(1, len(path)) // path[0] is the workflow's name
	for i := 1; i < len(path); i++ {
		switch {
		case i == 1 && (path[i] == "on_failure" || path[i] == "finally"):
			nodes = append(nodes, path[i])
			rest = i + 1
		case path[i] == "nodes" && i+1 < len(path):
			seg := path[i+1]
			if m := indexedNodeSegment.FindStringSubmatch(seg); m != nil {
				seg = m[1]
			}
			nodes = append(nodes, seg)
			i++
			rest = i + 1
		}
	}
	return strings.Join(nodes, "."), strings.Join(path[rest:], ".")
}
