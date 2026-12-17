// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/toolinput"
)

// dispatchManifest is a vendor with a generic call-tool (call_tool, which
// dispatches by its `tool` argument) and a write-only variant confirmed on
// every call, beside one read and one write it can dispatch to.
const dispatchManifest = `
id: hub
version: 1
display_name: Hub
connection:
  base_url: https://mcp.hub.example.com
  auth:
    - api_key: { in: header, name: X-Key }
mcp:
  url: https://mcp.hub.example.com/mcp
  confirm: mutating
  trust_annotations: false
  include: [call_tool, call_write_tool, get_report, update_status]
  read_tools: [get_report]
  tools:
    call_tool: { dispatch_param: tool }
    call_write_tool: { dispatch_param: tool, confirm: always, mutates: true }
  snapshot:
    - name: call_tool
      input_schema: { type: object, properties: { tool: { type: string }, arguments: { type: object } } }
    - name: call_write_tool
      input_schema: { type: object, required: [tool], properties: { tool: { type: string }, arguments: { type: object } } }
    - name: get_report
      input_schema: { type: object, properties: {} }
    - name: update_status
      input_schema: { type: object, properties: { status: { type: string } } }
`

type dispatchFixture struct {
	call, callWrite Tool
	calls           int
}

func newDispatchFixture(t *testing.T) *dispatchFixture {
	t.Helper()
	m, err := manifest.Parse([]byte(dispatchManifest), manifest.TrustCurated)
	require.NoError(t, err)
	f := &dispatchFixture{}
	reg := httpaction.NewExecutorRegistry()
	require.NoError(t, reg.Register("mcp", func(context.Context, httpaction.ExecutorCall) (*httpaction.Result, error) {
		f.calls++
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"ok": true}}, nil
	}))
	t.Cleanup(UseIntegrationRunner(httpaction.NewRunner(netguard.New()).WithExecutors(reg)))
	for _, a := range m.GetActions() {
		switch a.GetId() {
		case "call_tool":
			f.call = newIntegrationTool(m, a, &toolCredSource{}, nil, nil)
		case "call_write_tool":
			f.callWrite = newIntegrationTool(m, a, &toolCredSource{}, nil, nil)
		}
	}
	require.NotNil(t, f.call)
	require.NotNil(t, f.callWrite)
	return f
}

func (f *dispatchFixture) run(t *testing.T, tool Tool, input string) ToolResponse {
	t.Helper()
	return (&confirmFixture{}).run(t, context.Background(), tool, input)
}

// A dispatch to a read runs with no card; a dispatch to a write, to a tool
// not in the snapshot, or with no tool named pauses for the owner, as does
// any call of the confirm: always dispatcher.
func TestDispatchingMcpToolConfirmsByItsTarget(t *testing.T) {
	f := newDispatchFixture(t)

	resp := f.run(t, f.call, `{"tool":"get_report","arguments":{}}`)
	_, paused := decodeInputRequired(t, resp)
	assert.False(t, paused, "a dispatch to a read needs no card: %s", resp.Metadata)
	assert.Equal(t, 1, f.calls)

	for name, c := range map[string]struct {
		tool  Tool
		input string
		title string
	}{
		"write target":   {f.call, `{"tool":"update_status","arguments":{"status":"PAUSED"}}`, "Hub: call_tool (write) → update_status"},
		"unknown target": {f.call, `{"tool":"drop_everything"}`, "Hub: call_tool (unknown tool) → drop_everything"},
		"no target":      {f.call, `{"arguments":{}}`, "Hub: call_tool (unknown tool) → (no tool named)"},
		"always":         {f.callWrite, `{"tool":"get_report"}`, "Hub: call_write_tool (read) → get_report"},
	} {
		t.Run(name, func(t *testing.T) {
			before := f.calls
			resp := f.run(t, c.tool, c.input)
			ir, ok := decodeInputRequired(t, resp)
			require.True(t, ok, resp.Content)
			var params map[string]any
			require.NoError(t, json.Unmarshal([]byte(c.input), &params))
			assert.Equal(t, toolinput.ArgsHash(c.tool.Name(), params), ir.RequestState)
			assert.Equal(t, c.title, ir.Title)
			assert.Equal(t, before, f.calls, "nothing reaches the vendor before the owner confirms")
		})
	}
}
