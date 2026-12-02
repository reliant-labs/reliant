// Copyright (c) 2025 Reliant Labs
package tools

import (
	"sort"
	"sync"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// An agent node names the connection an integration's tools authenticate
// with through tools_config.connections ({github: <connection id>}). The name
// reaches a call as a binding of each of that integration's tools'
// `connection` parameter (ConnectionBindings), which every worker release
// since bindings existed applies: the parameter is hidden from the model,
// merged into the call, and an explicit connection id never falls back to the
// owner's default or a delegated authority (connauth.Credential). So a worker
// that predates tools_config.connections, and drops the field, still runs a
// named call as the named connection.

// ConnectionParamName is the parameter of an integration tool that names the
// saved connection it authenticates with (httpaction.ConnectionParam).
const ConnectionParamName = httpaction.ConnectionParam

var (
	namableOnce sync.Once
	// namable maps an integration id to its exposed tools whose parameters
	// declare `connection`, sorted.
	namable map[string][]string
	// namableManifests maps those integration ids to their manifests.
	namableManifests map[string]*reliantv1.IntegrationManifest
)

func loadNamable() {
	namableOnce.Do(func() {
		namable = map[string][]string{}
		namableManifests = map[string]*reliantv1.IntegrationManifest{}
		cat, err := catalog.Builtin()
		if err != nil {
			return
		}
		for _, m := range cat.Manifests() {
			if len(m.GetConnection().GetAuth()) == 0 {
				continue
			}
			for _, a := range m.GetActions() {
				if !a.GetTool().GetExpose() || !declaresConnectionParam(a) {
					continue
				}
				namable[m.GetId()] = append(namable[m.GetId()], manifest.ToolName(m, a))
				namableManifests[m.GetId()] = m
			}
			sort.Strings(namable[m.GetId()])
		}
	})
}

// declaresConnectionParam reports whether an action's parameter schema has a
// top-level `connection` property.
func declaresConnectionParam(a *reliantv1.ActionSpec) bool {
	props, ok := a.GetParams().AsMap()["properties"].(map[string]any)
	if !ok {
		return false
	}
	_, ok = props[ConnectionParamName]
	return ok
}

// ConnectionNamableIntegration reports whether integrationID authenticates
// with a connection and has agent tools that take one, so
// tools_config.connections may name a connection for it.
func ConnectionNamableIntegration(integrationID string) bool {
	loadNamable()
	return len(namable[integrationID]) > 0
}

// ConnectionNamableIntegrations lists, sorted, every integration
// tools_config.connections may name a connection for.
func ConnectionNamableIntegrations() []string {
	loadNamable()
	out := make([]string, 0, len(namable))
	for id := range namable {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ConnectionNamableTools lists, sorted, the agent tools of integrationID that
// take a `connection` parameter: the tools a named connection binds.
func ConnectionNamableTools(integrationID string) []string {
	loadNamable()
	return append([]string(nil), namable[integrationID]...)
}

// IntegrationOfTool is the integration an agent tool belongs to when it takes
// a `connection` parameter ("" and false otherwise).
func IntegrationOfTool(name string) (string, bool) {
	loadNamable()
	for id, names := range namable {
		i := sort.SearchStrings(names, name)
		if i < len(names) && names[i] == name {
			return id, true
		}
	}
	return "", false
}

// connectionSpecOf is the connection spec of an integration that has
// namable tools (nil for any other).
func connectionSpecOf(integrationID string) *reliantv1.ConnectionSpec {
	loadNamable()
	return namableManifests[integrationID].GetConnection()
}

// ConnectionBindings is what a node's resolved tools_config.connections binds:
// for each named integration, each of its tools' `connection` parameter, to
// the named id. An empty value names nothing and binds nothing, and a key
// that is not a namable integration binds nothing (validation refuses it).
func ConnectionBindings(named map[string]string) map[string]Bindings {
	out := map[string]Bindings{}
	for integrationID, connectionID := range named {
		if connectionID == "" {
			continue
		}
		for _, name := range ConnectionNamableTools(integrationID) {
			out[name] = Bindings{ConnectionParamName: LiteralBinding(connectionID)}
		}
	}
	return out
}
