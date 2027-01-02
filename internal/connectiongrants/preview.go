// Copyright (c) 2025 Reliant Labs

package connectiongrants

import (
	"context"
	"errors"
	"net/url"
	"sort"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"
	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/workflow/closuredigest"
	"github.com/reliant-labs/reliant/internal/workflow/model"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// Reference is one step of the closure that names the connection.
type Reference struct {
	// WorkflowRef is the definition the step is in (a Definition.Ref).
	WorkflowRef string
	NodeID      string
	// NodeKind is "action" or "call_llm".
	NodeKind string
	// URLHosts are the literal hosts the step's URLs name; a URL built at run
	// time contributes none.
	URLHosts []string
	// Line is the 1-based line of the step in ITS OWN definition's yaml; 0
	// when unknown.
	Line int
	// MayName is true for a step whose connection is an expression that could
	// not be resolved from the workflow's input defaults: it may name this
	// connection at run time, which no review of its text can rule out.
	MayName bool
}

// Preview is what an administrator reviews before granting a workflow.
type Preview struct {
	Closure    *Closure
	References []Reference
}

// PreviewWorkflow shows the workflow an administrator is about to grant: its
// digest (or why it has none), its definitions as authored, and every step of
// them that names the connection. It shows only what the caller may read
// (gateRoot), and a child workflow only when it belongs with the connection
// (gateChildren): an administrator never learns of, or reads, a definition
// that no grant of this connection could cover.
//
// requestID, when set, previews the workflow as that request of the
// connection was made: in its own context, so the digest shown is the one an
// approval of it recomputes. The workflow is the request's, and p must name
// it.
func (s *Service) PreviewWorkflow(ctx context.Context, a Access, connectionID string, p core.GrantPrincipal, requestID string) (*core.Connection, *Preview, error) {
	conn, err := s.administered(ctx, a.Caller, connectionID, a.OrgHint, true)
	if err != nil {
		return nil, nil, err
	}
	p.Kind, p.Digest = core.GrantPrincipalWorkflow, ""
	if err := s.gateRoot(ctx, a.Caller, conn, p); err != nil {
		return nil, nil, err
	}
	var rc core.GrantRequestContext
	requestedBy := ""
	if requestID != "" {
		req, err := s.deps.Requests.GetGrantRequest(ctx, conn.ID, requestID)
		if err != nil {
			if errors.Is(err, core.ErrGrantRequestNotFound) {
				return nil, nil, requestNotFound()
			}
			return nil, nil, err
		}
		if identityOf(req.Workflow) != identityOf(p) {
			return nil, nil, requestNotFound()
		}
		// Only a pending request supplies consent itself. Historical requests
		// use the ordinary child read gates, including any live owner grant.
		if req.Status == core.GrantRequestPending {
			requestedBy = requestConsentBy(req)
		}
		if rc, err = s.requestContext(ctx, req); err != nil {
			return nil, nil, err
		}
	} else {
		if err := s.gateProjectHint(ctx, a, conn, p); err != nil {
			return nil, nil, err
		}
		var err error
		if rc, err = s.contextFor(ctx, p, "", a.ProjectHint); err != nil {
			return nil, nil, err
		}
	}
	cl, err := s.closureOf(ctx, p, rc)
	if err != nil {
		return nil, nil, wrapRead(err)
	}
	if len(cl.Defs) == 0 {
		// Nothing resolved: there is no definition to show.
		return conn, &Preview{Closure: cl}, nil
	}
	if cl.Digest != "" {
		if err := s.gateChildren(ctx, a.Caller, conn, cl, requestedBy); err != nil {
			return nil, nil, err
		}
	} else {
		// With no digest the closure is incomplete (a ref that did not
		// resolve ends the walk): show the root, and no child it was cut
		// short of.
		cl.Defs = cl.Defs[:1]
	}
	if cl.PresetsCovered && !s.mayReadCatalog(ctx, a.Caller, conn, cl.ProjectID) {
		// The names and hashes say what the digest covers; the definitions
		// are the project's to show, to those who can read it.
		for i := range cl.Presets {
			cl.Presets[i].YAML = ""
		}
	}
	out := &Preview{Closure: cl}
	for _, d := range cl.Defs {
		out.References = append(out.References, referencesTo(d, conn.ID)...)
	}
	return conn, out, nil
}

// referencesTo finds every step of d that names connectionID, as a literal
// id or as an expression over the workflow's declared inputs that resolves
// to it.
func referencesTo(d Definition, connectionID string) []Reference {
	wf := d.Resolved.Workflow
	lines := nodeLines(d.YAML)
	inputs := inputDefaults(wf)
	eval := runtime.NewCELContextBuilder().WithWorkflow("", "").WithInputs(inputs)
	// match classifies one connection value: names when it is, or resolves
	// over the input defaults to, this connection's id; maybe when it is an
	// expression that does not (it could name this connection at run time,
	// whatever its default says). A literal that is another id is neither.
	match := func(raw string) (names, maybe bool) {
		if !strings.Contains(raw, "{{") {
			return strings.TrimSpace(raw) == connectionID, false
		}
		v, err := eval.EvalString(raw)
		if err == nil {
			if s, ok := v.(string); ok && strings.TrimSpace(s) == connectionID {
				return true, false
			}
		}
		return false, true
	}
	// A call_llm `connections` map: per-integration values, or the whole map
	// as one expression, which names the connection when it evaluates to a
	// map holding its id.
	matchMap := func(conns map[string]*structpb.Value) (names, maybe bool) {
		for key, v := range conns {
			raw := v.GetStringValue()
			if key == wfyaml.CELExprSentinelKey {
				if !strings.Contains(raw, "{{") {
					continue
				}
				val, err := eval.EvalString(raw)
				if m, isMap := val.(map[string]any); err == nil && isMap {
					for _, item := range m {
						if id, ok := item.(string); ok && strings.TrimSpace(id) == connectionID {
							return true, false
						}
					}
				}
				// An expression whose default map lacks this id may still
				// name it at run time, as any expression may.
				maybe = true
				continue
			}
			if _, isString := v.GetKind().(*structpb.Value_StringValue); !isString {
				continue
			}
			n, m := match(raw)
			if n {
				return true, false
			}
			maybe = maybe || m
		}
		return false, maybe
	}
	var out []Reference
	closuredigest.WalkNodes(wf, func(path string, node *reliantv1.Node) {
		var kind string
		var hosts []string
		var names, maybe bool
		switch {
		case node.GetAction() != nil:
			a := node.GetAction()
			if model.CelStringIsSet(a.GetConnection()) {
				names, maybe = match(model.CelStringRaw(a.GetConnection()))
			}
			kind, hosts = "action", actionHosts(a)
		case node.GetCallLlm() != nil:
			names, maybe = matchMap(node.GetCallLlm().GetConnections())
			kind = "call_llm"
		default:
			return
		}
		if !names && !maybe {
			return
		}
		out = append(out, Reference{
			WorkflowRef: d.Ref, NodeID: path, NodeKind: kind, URLHosts: hosts, Line: lines[path], MayName: !names,
		})
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out
}

// actionHosts are the literal hosts of an action's request URLs, sorted.
func actionHosts(a *reliantv1.ActionArgs) []string {
	set := map[string]bool{}
	for key, v := range a.GetWith() {
		eachURL(key, v, func(raw string) {
			if host := literalHost(raw); host != "" {
				set[host] = true
			}
		})
	}
	out := make([]string, 0, len(set))
	for h := range set {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

func eachURL(key string, v *structpb.Value, fn func(string)) {
	switch k := v.GetKind().(type) {
	case *structpb.Value_StringValue:
		if strings.EqualFold(key, "url") || strings.HasSuffix(strings.ToLower(key), "_url") || strings.EqualFold(key, "base_url") {
			fn(k.StringValue)
		}
	case *structpb.Value_StructValue:
		for kk, vv := range k.StructValue.GetFields() {
			eachURL(kk, vv, fn)
		}
	case *structpb.Value_ListValue:
		for _, vv := range k.ListValue.GetValues() {
			eachURL(key, vv, fn)
		}
	}
}

// literalHost is the host a URL names, or "" when its scheme or host is
// built at run time.
func literalHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.Contains(strings.SplitN(strings.TrimPrefix(raw, "https://"), "/", 2)[0], "{{") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || strings.Contains(u.Scheme, "{") {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// inputDefaults are the workflow's declared inputs at their defaults: what an
// expression over inputs resolves against when nothing else supplies them.
func inputDefaults(wf *reliantv1.Workflow) map[string]any {
	out := map[string]any{}
	for name, in := range wf.GetInputs() {
		if v := model.GetInputDefault(in); v != nil {
			out[name] = v
		}
	}
	return out
}

// nodeLines maps each node's dotted path (as closuredigest.WalkNodes names
// it) to the 1-based line of its `id:` in yaml text, 0 when unknown. Paths
// follow the document: inline bodies, loop bodies, on_failure and finally.
func nodeLines(src string) map[string]int {
	var doc yaml.Node
	if yaml.Unmarshal([]byte(src), &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	out := map[string]int{}
	var walkWorkflow func(m *yaml.Node, prefix string)
	walkNodes := func(list *yaml.Node, prefix string) {
		if list == nil || list.Kind != yaml.SequenceNode {
			return
		}
		for _, n := range list.Content {
			if n.Kind != yaml.MappingNode {
				continue
			}
			id, line := "", n.Line
			for i := 0; i+1 < len(n.Content); i += 2 {
				if n.Content[i].Value == "id" {
					id, line = n.Content[i+1].Value, n.Content[i].Line
				}
			}
			if id == "" {
				continue
			}
			path := prefix + id
			out[path] = line
			for i := 0; i+1 < len(n.Content); i += 2 {
				switch n.Content[i].Value {
				case "inline":
					walkWorkflow(n.Content[i+1], path+".")
				case "args", "workflow", "loop":
					// Node arguments are nested in some spellings.
					if v := n.Content[i+1]; v.Kind == yaml.MappingNode {
						for j := 0; j+1 < len(v.Content); j += 2 {
							if v.Content[j].Value == "inline" {
								walkWorkflow(v.Content[j+1], path+".")
							}
						}
					}
				}
			}
		}
	}
	walkWorkflow = func(m *yaml.Node, prefix string) {
		if m == nil || m.Kind != yaml.MappingNode {
			return
		}
		for i := 0; i+1 < len(m.Content); i += 2 {
			switch m.Content[i].Value {
			case "nodes":
				walkNodes(m.Content[i+1], prefix)
			case "on_failure":
				walkWorkflow(m.Content[i+1], prefix+"on_failure.")
			case "finally":
				walkWorkflow(m.Content[i+1], prefix+"finally.")
			case "sequence":
				// A workflow written as a sequence of steps.
				walkNodes(m.Content[i+1], prefix)
			}
		}
	}
	walkWorkflow(doc.Content[0], "")
	return out
}

// mayReadCatalog is whether caller may read the synced catalog of projectID,
// which holds the project's presets: the project belongs with the connection
// and they can read the project.
func (s *Service) mayReadCatalog(ctx context.Context, caller string, conn *core.Connection, projectID string) bool {
	if projectID == "" {
		return false
	}
	proj, err := s.deps.Projects.GetProject(ctx, projectID)
	if err != nil || proj == nil || !s.sameOwner(ctx, conn, proj.OrgID, proj.UserID) {
		return false
	}
	access, err := authz.ReadProjectAccess(authz.WithViewerReads(ctx), caller, proj)
	return err == nil && readsProjectDefinitions(access, proj)
}
