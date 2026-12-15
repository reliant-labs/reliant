package runtime

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// agentNode parses one call_llm node whose args (after model) are args.
func agentNode(t *testing.T, args string) *reliantv1.Node {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(`
name: named
inputs:
  github_connection: {type: string, default: ""}
  connections: {type: object, default: {}}
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [fast]}
` + args))
	require.NoError(t, err)
	require.Len(t, wf.GetNodes(), 1)
	return wf.GetNodes()[0]
}

func evalAgent(t *testing.T, node *reliantv1.Node, inputs map[string]any) (*reliantv1.Node, error) {
	t.Helper()
	return EvaluateNodeConfig(node, map[string]any{}, "wf-1", "named", inputs, nil, nil, nil)
}

// boundConnections is each tool's bound `connection`, by tool name.
func boundConnections(node *reliantv1.Node) map[string]string {
	out := map[string]string{}
	for tool, params := range node.GetCallLlm().GetToolsConfig().GetTools() {
		if v, ok := params.GetFields()[namedconn.Param]; ok {
			out[tool] = v.GetStringValue()
		}
	}
	return out
}

// A named connection becomes the `connection` binding of every agent tool of
// its integration, so an activity worker that predates the field still pins
// each call to it.
func TestExpandAgentConnections_BindsEveryToolOfTheIntegration(t *testing.T) {
	t.Parallel()
	node := agentNode(t, `      tools_config: {preloaded_tools: [github__user_get]}
      connections:
        github: "{{ inputs.github_connection }}"
`)
	resolved, err := evalAgent(t, node, map[string]any{"github_connection": "conn_org_1"})
	require.NoError(t, err)

	bound := boundConnections(resolved)
	githubTools := namedconn.Tools("github")
	require.NotEmpty(t, githubTools)
	require.Len(t, bound, len(githubTools), "only github's tools are bound")
	for _, tool := range githubTools {
		assert.Equal(t, "conn_org_1", bound[tool], tool)
	}
	assert.Equal(t, "conn_org_1", resolved.GetCallLlm().GetConnections()["github"].GetStringValue())
	assert.Empty(t, node.GetCallLlm().GetToolsConfig().GetTools(), "the definition itself is not mutated")
}

// The whole map may be one expression: an object binds, an empty one or a
// value of "" names nothing, and the integration keeps its usual resolution.
func TestExpandAgentConnections_WholeMapExpression(t *testing.T) {
	t.Parallel()
	node := agentNode(t, `      connections: "{{ inputs.connections }}"
`)
	resolved, err := evalAgent(t, node, map[string]any{"connections": map[string]any{"github": "conn_org_2"}})
	require.NoError(t, err)
	assert.Equal(t, "conn_org_2", boundConnections(resolved)["github__user_get"])

	for name, value := range map[string]any{
		"empty object": map[string]any{},
		"empty value":  map[string]any{"github": ""},
		"null value":   map[string]any{"github": nil},
		"unset (null)": nil,
	} {
		resolved, err := evalAgent(t, node, map[string]any{"connections": value})
		require.NoError(t, err, name)
		assert.Empty(t, boundConnections(resolved), name)
		assert.Empty(t, resolved.GetCallLlm().GetConnections(), name)
	}
}

// What a node meant to pin and cannot be read fails the node: it never runs
// as some other identity instead.
func TestExpandAgentConnections_RefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()
	whole := agentNode(t, `      connections: "{{ inputs.connections }}"
`)
	for name, value := range map[string]any{
		"not an object":       "conn_org_3",
		"a number for an id":  map[string]any{"github": 7},
		"unknown integration": map[string]any{"gitlab": "conn_x"},
	} {
		_, err := evalAgent(t, whole, map[string]any{"connections": value})
		assert.Error(t, err, name)
	}

	// A per-tool binding that contradicts the node's name is refused.
	contradicts := agentNode(t, `      tools_config:
        tools:
          github__user_get: {connection: "{{ inputs.github_connection }}"}
      connections:
        github: conn_org_4
`)
	_, err := evalAgent(t, contradicts, map[string]any{"github_connection": "conn_other"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name it once")

	// The same id named both ways is no contradiction.
	agrees, err := evalAgent(t, contradicts, map[string]any{"github_connection": "conn_org_4"})
	require.NoError(t, err)
	assert.Equal(t, "conn_org_4", boundConnections(agrees)["github__user_get"])
}
