// Copyright (c) 2026 Reliant Labs
package validation

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A workflow finds its own activation and changes it with invoke_tool nodes,
// reading list_triggers' structured output.
func TestInvokeToolTriggerNodesValidate(t *testing.T) {
	assert.Empty(t, computeFindings(t, `
name: tune-self
entry: [find]
nodes:
  - id: find
    type: invoke_tool
    args:
      tool: list_triggers
      params:
        workflow: "{{ workflow.name }}"
  - id: tune
    type: invoke_tool
    condition: "nodes.find.data.triggers.exists(t, t.id == trigger.?trigger_id.orValue(''))"
    args:
      tool: update_trigger_activation
      params:
        trigger_id: "{{ trigger.trigger_id }}"
        params: "{{ merge(nodes.find.data.triggers.filter(t, t.id == trigger.trigger_id)[0].params, {'quiet': true}) }}"
  - id: stop
    type: invoke_tool
    args:
      tool: pause_trigger
      params:
        trigger_id: "{{ nodes.tune.data.id }}"
edges:
  - from: find
    default: tune
  - from: tune
    default: stop
`))
}
