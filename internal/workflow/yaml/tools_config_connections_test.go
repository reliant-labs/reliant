// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"strings"
	"testing"
)

const connectionsPerKeyWorkflow = `
name: org-agent
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [flagship]}
      tools_config:
        preloaded_tools: [github__pr_get]
        connections:
          github: "{{ inputs.github_connection }}"
          slack: conn_abc
`

const connectionsWholeMapWorkflow = `
name: org-agent
entry: [agent]
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [flagship]}
      tools_config:
        connections: "{{ inputs.connections }}"
`

// Each key lands as a string Value, a literal id and an expression alike: the
// runtime resolves the expression and binds the result.
func TestParseToolsConfigConnectionsPerKey(t *testing.T) {
	wf, err := ParseWorkflow([]byte(connectionsPerKeyWorkflow))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conns := wf.GetNodes()[0].GetCallLlm().GetToolsConfig().GetConnections()
	if len(conns) != 2 {
		t.Fatalf("expected 2 connections, got %v", conns)
	}
	if got := conns["github"].GetStringValue(); got != "{{ inputs.github_connection }}" {
		t.Errorf("github: got %q", got)
	}
	if got := conns["slack"].GetStringValue(); got != "conn_abc" {
		t.Errorf("slack: got %q", got)
	}
}

// The whole map as one expression is stored as the sentinel entry whose
// Value is the expression string; the runtime unwraps it after resolution.
func TestParseToolsConfigConnectionsWholeMapExpression(t *testing.T) {
	wf, err := ParseWorkflow([]byte(connectionsWholeMapWorkflow))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	conns := wf.GetNodes()[0].GetCallLlm().GetToolsConfig().GetConnections()
	if len(conns) != 1 {
		t.Fatalf("expected the single sentinel entry, got %v", conns)
	}
	if got := conns[CELExprSentinelKey].GetStringValue(); got != "{{ inputs.connections }}" {
		t.Errorf("sentinel: got %q", got)
	}
}

// A bare non-expression scalar is not a map and is not an expression.
func TestParseToolsConfigConnectionsRejectsLiteralScalar(t *testing.T) {
	src := strings.Replace(connectionsWholeMapWorkflow, `"{{ inputs.connections }}"`, "conn_abc", 1)
	if _, err := ParseWorkflow([]byte(src)); err == nil {
		t.Fatal("expected a literal scalar for connections to be rejected")
	}
}

// Only connections takes the whole-map expression: an action's `with` (also
// map<string, Value>) keeps refusing a scalar.
func TestParseValueMapWholeExpressionOnlyForConnections(t *testing.T) {
	src := []byte(`
name: act
entry: [act]
nodes:
  - id: act
    type: action
    args:
      uses: github/pr_get@1
      with: "{{ inputs.params }}"
`)
	if _, err := ParseWorkflow(src); err == nil {
		t.Fatal("expected a scalar `with` to stay rejected")
	}
}

// Both forms marshal back as written and re-parse to the same proto.
func TestMarshalToolsConfigConnectionsRoundTrip(t *testing.T) {
	for name, src := range map[string]string{
		"per key":   connectionsPerKeyWorkflow,
		"whole map": connectionsWholeMapWorkflow,
	} {
		t.Run(name, func(t *testing.T) {
			wf, err := ParseWorkflow([]byte(src))
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			out, err := MarshalWorkflow(wf)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			if strings.Contains(string(out), CELExprSentinelKey) {
				t.Errorf("marshalled YAML leaks the sentinel key:\n%s", out)
			}
			again, err := ParseWorkflow(out)
			if err != nil {
				t.Fatalf("re-parse: %v\n%s", err, out)
			}
			want := wf.GetNodes()[0].GetCallLlm().GetToolsConfig().GetConnections()
			got := again.GetNodes()[0].GetCallLlm().GetToolsConfig().GetConnections()
			if len(got) != len(want) {
				t.Fatalf("round trip: got %v want %v", got, want)
			}
			for k, v := range want {
				if got[k].GetStringValue() != v.GetStringValue() {
					t.Errorf("round trip %q: got %q want %q", k, got[k].GetStringValue(), v.GetStringValue())
				}
			}
		})
	}
}
