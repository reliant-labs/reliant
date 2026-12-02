// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"sort"
	"strings"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"google.golang.org/protobuf/types/known/structpb"
)

// validateToolsConfigConnections checks every call_llm node's
// tools_config.connections: each key an integration whose agent tools take a
// connection, each value a non-empty string (a connection id or a {{ }}
// expression), and no integration named both here and per tool.
//
// A bad key would otherwise bind nothing and the agent would run with the
// owner's usual resolution, or none at all for an Engine app's service account,
// which reads as "the org connection does not work" rather than as a typo.
//
// The whole map supplied as one expression (`connections: "{{ inputs.x }}"`)
// rides as the CEL sentinel; its content does not exist until the run has
// inputs, so only its expression is checked (with every other template).
func validateToolsConfigConnections(wf *reliantv1.Workflow, result *Result) {
	walkWorkflowNodes(wf, nil, func(node *reliantv1.Node, nodePath []string) {
		toolsConfig := node.GetCallLlm().GetToolsConfig()
		connections := toolsConfig.GetConnections()
		if len(connections) == 0 {
			return
		}
		path := joinPath(nodePath, "tools_config", "connections")

		integrations := make([]string, 0, len(connections))
		for integration := range connections {
			integrations = append(integrations, integration)
		}
		sort.Strings(integrations)

		for _, integration := range integrations {
			if integration == wfyaml.CELExprSentinelKey {
				continue
			}
			if !namedconn.Namable(integration) {
				result.AddErrorWithSuggestion(
					CategoryToolBinding, path, integration,
					fmt.Sprintf("%q is not an integration whose agent tools take a connection; tools_config.connections is keyed by integration id (known: %s)",
						integration, strings.Join(namedconn.Integrations(), ", ")),
					didYouMeanIntegration(integration),
				)
				continue
			}

			value := connections[integration]
			if s, ok := value.GetKind().(*structpb.Value_StringValue); !ok || strings.TrimSpace(s.StringValue) == "" {
				result.AddError(CategoryToolBinding, path, integration,
					fmt.Sprintf("the connection for %q must be a connection id or a {{ }} expression, got %s; leave the key out to name no connection",
						integration, describeConnectionValue(value)))
			}

			for _, tool := range namedconn.Tools(integration) {
				if _, bound := toolsConfig.GetTools()[tool].GetFields()[namedconn.Param]; bound {
					result.AddErrorWithSuggestion(
						CategoryToolBinding, joinPath(nodePath, "tools_config", "tools", tool), namedconn.Param,
						fmt.Sprintf("%q is an %s tool, and tools_config.connections already names the %s connection: a connection set in both places contradicts itself",
							tool, integration, integration),
						fmt.Sprintf("name it once: drop tools_config.tools.%s.%s, or drop tools_config.connections.%s", tool, namedconn.Param, integration),
					)
				}
			}
		}
	})
}

// describeConnectionValue names what a non-string value is, for the error.
func describeConnectionValue(v *structpb.Value) string {
	switch v.GetKind().(type) {
	case *structpb.Value_StringValue:
		return "an empty string"
	case *structpb.Value_NumberValue:
		return "a number"
	case *structpb.Value_BoolValue:
		return "a boolean"
	case *structpb.Value_StructValue:
		return "an object"
	case *structpb.Value_ListValue:
		return "a list"
	default:
		return "null"
	}
}

// didYouMeanIntegration suggests a namable integration for a misspelled one.
func didYouMeanIntegration(name string) string {
	lowered := strings.ToLower(name)
	var near []string
	for _, candidate := range namedconn.Integrations() {
		if strings.Contains(candidate, lowered) || strings.Contains(lowered, candidate) {
			near = append(near, candidate)
		}
	}
	if len(near) == 0 {
		return ""
	}
	return "did you mean: " + strings.Join(near, ", ")
}
