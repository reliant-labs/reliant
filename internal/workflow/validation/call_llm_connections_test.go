// Copyright (c) 2025 Reliant Labs
package validation

import (
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
)

// connectionErrors is the errors a source's call_llm connections argument (and
// the tools_config.tools it may contradict) produces.
func connectionErrors(t *testing.T, source string) []*Error {
	t.Helper()
	var out []*Error
	for _, e := range staticAnalysisOf(t, source).Errors() {
		path := strings.Join(e.Path, ".")
		if strings.Contains(path, "connections") || strings.Contains(path, "tools_config") {
			out = append(out, e)
		}
	}
	return out
}

// connectionsWorkflow is a one-node workflow whose call_llm args end with
// argsTail (indented six spaces, as an args key).
func connectionsWorkflow(argsTail string) string {
	return `
name: org-agent
entry: [agent]
inputs:
  github_connection: {type: string, default: ""}
  connections: {type: object, default: {}}
nodes:
  - id: agent
    type: call_llm
    args:
      model: {tags: [flagship]}
` + argsTail
}

func TestCallLLMConnectionsValid(t *testing.T) {
	if !namedconn.Namable("github") {
		t.Fatal("github must be a namable integration for these tests")
	}
	for name, block := range map[string]string{
		"literal id": `      connections:
        github: conn_abc
`,
		"per-key expression": `      connections:
        github: "{{ inputs.github_connection }}"
`,
		"whole-map expression": `      connections: "{{ inputs.connections }}"
`,
	} {
		t.Run(name, func(t *testing.T) {
			if errs := connectionErrors(t, connectionsWorkflow(block)); len(errs) != 0 {
				t.Fatalf("expected no errors, got %v", errs)
			}
		})
	}
}

func TestCallLLMConnectionsUnknownIntegration(t *testing.T) {
	errs := connectionErrors(t, connectionsWorkflow(`      connections:
        githubb: conn_abc
`))
	if len(errs) != 1 {
		t.Fatalf("expected 1 error, got %v", errs)
	}
	e := errs[0]
	if e.Field != "githubb" || !strings.Contains(e.Message, "github") {
		t.Errorf("error should name the key and list the known integrations: %v", e)
	}
	if strings.Contains(e.Message, "tools_config") {
		t.Errorf("connections is a call_llm argument, not a tools_config key: %v", e)
	}
	if !strings.HasSuffix(strings.Join(e.Path, "."), "agent.connections") {
		t.Errorf("error should point at the node's connections, got path %v", e.Path)
	}
	if !strings.Contains(e.Suggestion, "did you mean: github") {
		t.Errorf("expected a did-you-mean for github, got %q", e.Suggestion)
	}
}

func TestCallLLMConnectionsValueMustBeNonEmptyString(t *testing.T) {
	for name, value := range map[string]string{
		"empty":  `""`,
		"number": `42`,
		"object": `{id: conn_abc}`,
		"null":   `null`,
	} {
		t.Run(name, func(t *testing.T) {
			errs := connectionErrors(t, connectionsWorkflow(`      connections:
        github: `+value+`
`))
			if len(errs) != 1 || errs[0].Field != "github" {
				t.Fatalf("expected 1 error on github, got %v", errs)
			}
		})
	}
}

// Naming the integration's connection and binding one of its tools'
// connection parameter is the same setting twice; one of them would silently
// lose, so it is refused.
func TestCallLLMConnectionsContradictsPerToolBinding(t *testing.T) {
	tools := namedconn.Tools("github")
	if len(tools) == 0 {
		t.Fatal("github has no connection-taking tools")
	}
	errs := connectionErrors(t, connectionsWorkflow(`      tools_config:
        tools:
          `+tools[0]+`:
            connection: conn_other
      connections:
        github: conn_abc
`))
	var contradiction *Error
	for _, e := range errs {
		if e.Field == namedconn.Param && strings.Contains(e.Message, "contradicts") {
			contradiction = e
		}
	}
	if contradiction == nil {
		t.Fatalf("expected a contradiction error, got %v", errs)
	}
	if !strings.HasSuffix(strings.Join(contradiction.Path, "."), "tools_config.tools."+tools[0]) {
		t.Errorf("error should point at the per-tool binding, got path %v", contradiction.Path)
	}
}

// Inline bodies are walked like the root graph.
func TestCallLLMConnectionsInlineBody(t *testing.T) {
	errs := connectionErrors(t, `
name: outer
entry: [loop]
nodes:
  - id: loop
    type: loop
    parallel: true
    items: "{{ [1, 2] }}"
    inline:
      entry: [agent]
      nodes:
        - id: agent
          type: call_llm
          args:
            model: {tags: [flagship]}
            connections:
              nope: conn_abc
`)
	if len(errs) != 1 || errs[0].Field != "nope" {
		t.Fatalf("expected the inline node's bad key reported, got %v", errs)
	}
}
