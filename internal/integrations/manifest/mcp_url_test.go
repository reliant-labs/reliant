package manifest

import (
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
)

// mcpWorkspace is mcpBase with a per-connection workspace in mcp.url's path.
var mcpWorkspace = strings.Replace(strings.Replace(mcpBase,
	"  base_url: https://mcp.acme.example\n",
	"  base_url: https://mcp.acme.example\n  connection_params:\n    - { name: workspace, pattern: \"[a-z0-9-]{1,40}\" }\n", 1),
	"url: https://mcp.acme.example/mcp", `url: "https://mcp.acme.example/mcp/w/{{ connection.params.workspace }}"`, 1)

func TestMcpTemplatedURL(t *testing.T) {
	m, err := Parse([]byte(mcpWorkspace), TrustCurated)
	if err != nil {
		t.Fatalf("a path-templated mcp.url of a declared param loads: %v", err)
	}
	got, err := McpURL(m.GetMcp(), map[string]string{"workspace": "team a/b"})
	if err != nil || got != "https://mcp.acme.example/mcp/w/team%20a%2Fb" {
		t.Errorf("McpURL = %q, %v: the param fills the segment, path-escaped", got, err)
	}
	if _, err := McpURL(m.GetMcp(), nil); err == nil || !strings.Contains(err.Error(), "workspace") {
		t.Errorf("McpURL without the param: want an error naming it, got %v", err)
	}
	literal := &reliantv1.McpBackend{Url: "https://mcp.acme.example/mcp"}
	if got, err := McpURL(literal, nil); err != nil || got != literal.GetUrl() {
		t.Errorf("a literal url is returned as is: %q, %v", got, err)
	}

	const tmplURL = `url: "https://mcp.acme.example/mcp/w/{{ connection.params.workspace }}"`
	for name, c := range map[string]struct{ url, want string }{
		"host templated":  {`url: "https://{{ connection.params.workspace }}.acme.example/mcp"`, "host stays literal"},
		"unknown param":   {`url: "https://mcp.acme.example/mcp/w/{{ connection.params.team }}"`, `unknown connection param "team"`},
		"not a param":     {`url: "https://mcp.acme.example/mcp/w/{{ run.id }}"`, "may be interpolated"},
		"query templated": {`url: "https://mcp.acme.example/mcp?w={{ connection.params.workspace }}"`, "not the query"},
	} {
		doc := strings.Replace(mcpWorkspace, tmplURL, c.url, 1)
		if _, err := Parse([]byte(doc), TrustCurated); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}
}

const mcpDispatch = `
id: hub
version: 1
connection:
  base_url: https://mcp.hub.example
  auth:
    - api_key: { in: header, name: X-Key }
mcp:
  url: https://mcp.hub.example/mcp
  confirm: mutating
  trust_annotations: false
  include: [call_tool, call_write_tool, get_report, update_status]
  read_tools: [get_report]
  tools:
    call_tool: { dispatch_param: tool }
    call_write_tool: { dispatch_param: tool, confirm: always, mutates: true }
  snapshot:
    - name: call_tool
      input_schema: { type: object, properties: { tool: { type: string }, n: { type: integer } } }
    - name: call_write_tool
      input_schema: { type: object, properties: { tool: { type: string } } }
    - name: get_report
      input_schema: { type: object }
    - name: update_status
      input_schema: { type: object }
`

func TestMcpDispatchParam(t *testing.T) {
	m, err := Parse([]byte(mcpDispatch), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	call, write, report := actionByID(t, m, "call_tool"), actionByID(t, m, "call_write_tool"), actionByID(t, m, "get_report")
	if !call.GetMutates() || call.GetConfirm() != ConfirmAlways {
		t.Errorf("a dispatcher is a write at load: mutates %v, confirm %q", call.GetMutates(), call.GetConfirm())
	}
	for name, c := range map[string]struct {
		a      *reliantv1.ActionSpec
		params map[string]any
		want   bool
	}{
		"read target":         {call, map[string]any{"tool": "get_report"}, true},
		"write target":        {call, map[string]any{"tool": "update_status"}, false},
		"unknown target":      {call, map[string]any{"tool": "nope"}, false},
		"dispatcher target":   {call, map[string]any{"tool": "call_tool"}, false},
		"missing argument":    {call, map[string]any{}, false},
		"non-string argument": {call, map[string]any{"tool": 7}, false},
		"confirm always":      {write, map[string]any{"tool": "get_report"}, false},
		"not a dispatcher":    {report, map[string]any{"tool": "get_report"}, false},
	} {
		if got := McpCallReads(m, c.a, c.params); got != c.want {
			t.Errorf("%s: McpCallReads = %v, want %v", name, got, c.want)
		}
	}

	for name, c := range map[string]struct{ from, to, want string }{
		"unknown property": {"call_tool: { dispatch_param: tool }", "call_tool: { dispatch_param: name }", "not a property"},
		"not a string":     {"call_tool: { dispatch_param: tool }", "call_tool: { dispatch_param: n }", "string property"},
		"dispatcher read":  {"call_tool: { dispatch_param: tool }", "call_tool: { dispatch_param: tool, mutates: false }", "classifies as a read"},
	} {
		doc := strings.Replace(mcpDispatch, c.from, c.to, 1)
		if _, err := Parse([]byte(doc), TrustCurated); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}
}
