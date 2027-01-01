// Copyright (c) 2025 Reliant Labs

package namedrefs_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/namedconn/namedrefs"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const named = `
name: pr-review
inputs:
  github_connection: {type: string, default: ""}
  event_conn: {type: string, default: ""}
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [fast]}
      tools_config: {preloaded_tools: [github__pr_get]}
      connections:
        github: "{{ inputs.github_connection }}"
  - id: review
    type: workflow
    ref: builtin://autopilot-agent
    args:
      connections: {github: conn_literal}
  - id: from_output
    type: call_llm
    args:
      model: {tags: [fast]}
      connections:
        github: "{{ nodes.agent.response_text }}"
  - id: from_event
    type: call_llm
    args:
      model: {tags: [fast]}
      connections: "{{ {'github': inputs.event_conn} }}"
`

func TestCollect(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(named))
	require.NoError(t, err)
	values := map[string]any{"github_connection": "conn_org_a", "event_conn": "conn_evt"}

	refs := namedrefs.Collect(wf, values, nil)
	assert.Equal(t, []namedrefs.Ref{
		{Node: "agent", IntegrationID: "github", ConnectionID: "conn_org_a"},
		{Node: "from_event", IntegrationID: "github", ConnectionID: "conn_evt"},
		{Node: "review", IntegrationID: "github", ConnectionID: "conn_literal"},
	}, refs, "a name read from a node's output is left to the run")

	skipEvent := func(expr string) bool { return strings.Contains(expr, "event_conn") }
	refs = namedrefs.Collect(wf, map[string]any{"github_connection": "", "event_conn": "x"}, skipEvent)
	assert.Equal(t, []namedrefs.Ref{{Node: "review", IntegrationID: "github", ConnectionID: "conn_literal"}}, refs,
		"empty names nothing, and what skip says only a run supplies is left out")
}

// An inline body reads its node's args over the workflow's inputs, so a
// connection it names through one is the arg's, and one whose arg only a run
// supplies is left to the run, never read as the workflow's own input.
func TestCollect_InlineBodyArgs(t *testing.T) {
	t.Parallel()
	wf, err := wfyaml.ParseWorkflow([]byte(`
name: bodies
inputs:
  conn: {type: string, default: ""}
entry: [first]
nodes:
  - id: first
    type: workflow
    args: {conn: conn_arg}
    inline:
      inputs: {conn: {type: string}}
      entry: [in_body]
      nodes:
        - {id: in_body, type: call_llm, args: {model: {tags: [fast]}, connections: {github: "{{ inputs.conn }}"}}}
  - id: second
    type: loop
    while: iter.iteration < 2
    args: {conn: "{{ nodes.first.conn }}"}
    inline:
      inputs: {conn: {type: string}}
      entry: [in_loop]
      nodes:
        - {id: in_loop, type: call_llm, args: {model: {tags: [fast]}, connections: {github: "{{ inputs.conn }}"}}}
  - id: undeclared
    type: workflow
    args: {conn: conn_ignored}
    inline:
      entry: [in_undeclared]
      nodes:
        - {id: in_undeclared, type: call_llm, args: {model: {tags: [fast]}, connections: {github: "{{ inputs.conn }}"}}}
  - {id: outside, type: call_llm, args: {model: {tags: [fast]}, connections: {github: "{{ inputs.conn }}"}}}
`))
	require.NoError(t, err)
	assert.Equal(t, []namedrefs.Ref{
		{Node: "in_body", IntegrationID: "github", ConnectionID: "conn_arg"},
		{Node: "in_undeclared", IntegrationID: "github", ConnectionID: "conn_root"},
		{Node: "outside", IntegrationID: "github", ConnectionID: "conn_root"},
	}, namedrefs.Collect(wf, map[string]any{"conn": "conn_root"}, nil))
}
