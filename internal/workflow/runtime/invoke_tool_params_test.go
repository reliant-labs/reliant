// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"testing"

	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// update_trigger_activation replaces the params map, so a workflow merges its
// change into the params list_triggers gave it: the node's param must reach
// the tool as that whole map.
func TestInvokeToolParamsMergeIntoAListedActivationsParams(t *testing.T) {
	wf, err := wfyaml.ParseWorkflow([]byte(`
name: tune
entry: [tune]
nodes:
  - id: tune
    type: invoke_tool
    args:
      tool: update_trigger_activation
      params:
        trigger_id: "{{ nodes.find.data.triggers[0].id }}"
        params: "{{ merge(nodes.find.data.triggers[0].params, {'quiet': true}) }}"
`))
	require.NoError(t, err)
	nodes := map[string]interface{}{"find": map[string]interface{}{"data": map[string]interface{}{"triggers": []interface{}{
		map[string]interface{}{"id": "t1", "params": map[string]interface{}{"repos": []interface{}{"a/b"}, "quiet": false}},
	}}}}

	node, err := EvaluateNodeConfig(wf.Nodes[0], nodes, "wf", "tune", map[string]interface{}{}, nil, nil, nil)
	require.NoError(t, err)
	params := node.GetInvokeTool().GetParams()
	require.Equal(t, "t1", params["trigger_id"].AsInterface())
	require.Equal(t, map[string]interface{}{"repos": []interface{}{"a/b"}, "quiet": true}, params["params"].AsInterface())
}
