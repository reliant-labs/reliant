// Copyright (c) 2025 Reliant Labs

// Package namedconn is what an agent node's `connections` argument means:
// the saved connection each named integration's agent tools authenticate
// with ({github: <connection id>}).
//
// A name reaches a call as a binding of the `connection` parameter of each of
// that integration's tools (Bindings), which every worker release since tool
// bindings existed applies: the parameter is hidden from the model, merged
// into the call, and an explicit connection id never falls back to the run
// owner's default or a delegated authority (connauth.Credential). So a worker
// that predates the argument (a workflow worker refuses it at parse) still
// runs a named call as the named connection, or not at all.
//
//forge:exclude-contract: pure functions over the builtin integration catalog; no state, no I/O, nothing to mock
package namedconn

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"google.golang.org/protobuf/types/known/structpb"
)

// Param is the parameter of an integration tool that names the saved
// connection it authenticates with (httpaction.ConnectionParam).
const Param = httpaction.ConnectionParam

var (
	loadOnce sync.Once
	// toolsByIntegration maps an integration id to its exposed tools whose
	// parameters declare `connection`, sorted.
	toolsByIntegration map[string][]string
	// integrationByTool is the inverse.
	integrationByTool map[string]string
	specs             map[string]*reliantv1.ConnectionSpec
)

func load() {
	loadOnce.Do(func() {
		toolsByIntegration = map[string][]string{}
		integrationByTool = map[string]string{}
		specs = map[string]*reliantv1.ConnectionSpec{}
		cat, err := catalog.Builtin()
		if err != nil {
			return
		}
		for _, m := range cat.Manifests() {
			if len(m.GetConnection().GetAuth()) == 0 {
				continue
			}
			for _, a := range m.GetActions() {
				if !a.GetTool().GetExpose() || !declaresParam(a) {
					continue
				}
				name := manifest.ToolName(m, a)
				toolsByIntegration[m.GetId()] = append(toolsByIntegration[m.GetId()], name)
				integrationByTool[name] = m.GetId()
				specs[m.GetId()] = m.GetConnection()
			}
			sort.Strings(toolsByIntegration[m.GetId()])
		}
	})
}

// declaresParam reports whether an action's parameter schema has a top-level
// `connection` property.
func declaresParam(a *reliantv1.ActionSpec) bool {
	props, ok := a.GetParams().AsMap()["properties"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = props[Param]
	return ok
}

// Namable reports whether integrationID authenticates with a connection and
// has agent tools that take one, so a call_llm node's `connections` may name a
// connection for it.
func Namable(integrationID string) bool {
	load()
	return len(toolsByIntegration[integrationID]) > 0
}

// Integrations lists, sorted, every integration a call_llm node's `connections` may
// name a connection for.
func Integrations() []string {
	load()
	out := make([]string, 0, len(toolsByIntegration))
	for id := range toolsByIntegration {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Tools lists, sorted, the agent tools of integrationID that take a
// `connection` parameter: the tools a named connection binds.
func Tools(integrationID string) []string {
	load()
	return append([]string(nil), toolsByIntegration[integrationID]...)
}

// IntegrationOf is the integration an agent tool belongs to when it takes a
// `connection` parameter ("" and false otherwise).
func IntegrationOf(tool string) (string, bool) {
	load()
	id, ok := integrationByTool[tool]
	return id, ok
}

// Spec is the connection spec of a namable integration (nil for any other).
func Spec(integrationID string) *reliantv1.ConnectionSpec {
	load()
	return specs[integrationID]
}

// FromValues reads a node's resolved `connections` argument: integration id
// to connection id. A null or empty value names nothing and is left out. Any
// other value that is not a string, and a key that is not a namable
// integration, is an error: a node that meant to pin an identity never runs
// as another one because its name could not be read.
func FromValues(values map[string]*structpb.Value) (map[string]string, error) {
	out := map[string]string{}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, integrationID := range keys {
		v := values[integrationID]
		var id string
		switch k := v.GetKind().(type) {
		case nil, *structpb.Value_NullValue:
			continue
		case *structpb.Value_StringValue:
			id = strings.TrimSpace(k.StringValue)
		default:
			return nil, fmt.Errorf("connections.%s: a connection is named by its id, a string; got %s", integrationID, kindName(v))
		}
		if id == "" {
			continue
		}
		if !Namable(integrationID) {
			return nil, fmt.Errorf("connections.%s: no integration %q has agent tools that take a connection (known: %s)",
				integrationID, integrationID, strings.Join(Integrations(), ", "))
		}
		out[integrationID] = id
	}
	return out, nil
}

func kindName(v *structpb.Value) string {
	switch v.GetKind().(type) {
	case *structpb.Value_NumberValue:
		return "a number"
	case *structpb.Value_BoolValue:
		return "a boolean"
	case *structpb.Value_StructValue:
		return "an object"
	case *structpb.Value_ListValue:
		return "a list"
	}
	return "an unknown value"
}

// Bindings is what named binds: for each named integration, each of its
// tools' `connection` parameter to the named id, keyed by tool name.
func Bindings(named map[string]string) map[string]string {
	out := map[string]string{}
	for integrationID, connectionID := range named {
		if connectionID == "" {
			continue
		}
		for _, tool := range Tools(integrationID) {
			out[tool] = connectionID
		}
	}
	return out
}
