// Copyright (c) 2025 Reliant Labs

// Package namedrefs finds, before any run exists, the connections a workflow
// names for its agents' integration tools: each call_llm node's `connections`
// argument, and the `connections` argument a workflow node passes its child
// (builtin://autopilot-agent's input). Enabling an automation and publishing
// an Engine workflow both check what it finds.
//
//forge:exclude-contract: a pure walk of a parsed workflow; no state, no I/O, nothing to mock
package namedrefs

import (
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	runtime "github.com/reliant-labs/reliant/internal/workflow/runtime"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"google.golang.org/protobuf/types/known/structpb"
)

// Ref is one connection a workflow names for an agent.
type Ref struct {
	// Node is the id of the node that names it.
	Node          string
	IntegrationID string
	ConnectionID  string
}

// Collect lists, sorted and once each, the connections wf names for agents
// that resolve against values (its effective inputs): literals, and {{ }}
// expressions over those values, in the root graph, inline bodies, loop
// bodies, on_failure and finally. A name that does not resolve now (it reads
// a node's output, or skip says it reads what only a run or an event
// supplies), or resolves to "", is left out: the run checks it, and never
// falls back from it.
//
// skip may be nil.
func Collect(wf *reliantv1.Workflow, values map[string]any, skip func(expr string) bool) []Ref {
	eval := runtime.NewCELContextBuilder().WithWorkflow("", "").WithInputs(values)
	evalString := func(raw string) (any, bool) {
		if !strings.Contains(raw, "{{") {
			return raw, true
		}
		if skip != nil && skip(raw) {
			return nil, false
		}
		out, err := eval.EvalString(raw)
		return out, err == nil
	}
	resolve := func(v *structpb.Value) (any, bool) {
		if s, ok := v.GetKind().(*structpb.Value_StringValue); ok {
			return evalString(s.StringValue)
		}
		return v.AsInterface(), true
	}
	var out []Ref
	seen := map[Ref]bool{}
	add := func(node string, named any) {
		m, ok := named.(map[string]any)
		if !ok {
			return
		}
		for integrationID, v := range m {
			id := v
			if s, ok := v.(string); ok {
				if id, ok = evalString(s); !ok {
					continue
				}
			}
			conn, _ := id.(string)
			if conn = strings.TrimSpace(conn); conn == "" {
				continue
			}
			ref := Ref{Node: node, IntegrationID: integrationID, ConnectionID: conn}
			if !seen[ref] {
				seen[ref] = true
				out = append(out, ref)
			}
		}
	}
	fromValues := func(node string, values map[string]*structpb.Value) {
		if sentinel, ok := values[wfyaml.CELExprSentinelKey]; ok && len(values) == 1 {
			if whole, ok := resolve(sentinel); ok {
				add(node, whole)
			}
			return
		}
		m := map[string]any{}
		for k, v := range values {
			if resolved, ok := resolve(v); ok {
				m[k] = resolved
			}
		}
		add(node, m)
	}
	var walk func(*reliantv1.Workflow, int)
	walk = func(w *reliantv1.Workflow, depth int) {
		if w == nil || depth > 32 {
			return
		}
		walk(w.GetOnFailure(), depth+1)
		walk(w.GetFinally(), depth+1)
		for _, node := range w.GetNodes() {
			if args := node.GetCallLlm(); len(args.GetConnections()) > 0 {
				fromValues(node.GetId(), args.GetConnections())
			}
			if a := node.GetWorkflow(); a != nil {
				if inline := a.GetInline(); inline != nil {
					walk(inline, depth+1)
				} else if v, ok := a.GetArgs()["connections"]; ok {
					if resolved, ok := resolve(v); ok {
						add(node.GetId(), resolved)
					}
				}
			}
			if l := node.GetLoop(); l != nil {
				walk(l.GetInline(), depth+1)
			}
		}
	}
	walk(wf, 0)
	sort.Slice(out, func(i, j int) bool {
		if out[i].Node != out[j].Node {
			return out[i].Node < out[j].Node
		}
		if out[i].IntegrationID != out[j].IntegrationID {
			return out[i].IntegrationID < out[j].IntegrationID
		}
		return out[i].ConnectionID < out[j].ConnectionID
	})
	return out
}
