// Copyright (c) 2026 Reliant Labs

package lint

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func secretHeaderFindings(t *testing.T, node string) []Finding {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(`name: fixture
entry: [call]
secrets:
  API_KEY: {environment: acme/prod}
  OTHER: {environment: acme/prod}
nodes:
` + node + `
- id: done
  type: save_message
  args: {role: assistant, content: 'error {{ nodes.call.is_error }}'}
edges:
- {from: call, default: done}
`))
	require.NoError(t, err)
	return findingsOf(Check(Input{Workflow: wf}), RuleSecretHeaderUnpinned)
}

// A secret in an http/request@1 header is a warning, never an error, that names
// the headers and the way out; a step with no secret header, one that names a
// connection, and a secret in some other action's credential slot are clean.
func TestSecretHeaderIsAWarningNamingTheHeaders(t *testing.T) {
	got := secretHeaderFindings(t, `- id: call
  type: action
  uses: http/request@1
  with:
    url: https://api.example.com/v1
    headers: {Authorization: "Bearer {{ secrets.API_KEY }}", X-Api-Key: "{{ secrets.OTHER }}", Accept: application/json}`)
	require.Len(t, got, 1)
	assert.Equal(t, SeverityWarning, got[0].Severity)
	assert.Equal(t, "call", got[0].Node)
	assert.Contains(t, got[0].Message, "Authorization, X-Api-Key")
	assert.NotContains(t, got[0].Message, "Accept")
	assert.Contains(t, got[0].Message, "secret headers to third-party APIs should move to a host-pinned connection; secret access entries without hosts will stop resolving in a future release")

	for name, node := range map[string]string{
		"no secret header": `- id: call
  type: action
  uses: http/request@1
  with: {url: "https://api.example.com/v1", headers: {Accept: application/json}}`,
		"a connection": `- id: call
  type: action
  uses: http/request@1
  connection: acme-orders
  with: {url: "https://api.example.com/v1"}`,
		"an integration's credential slot": `- id: call
  type: action
  uses: github/user.get@1
  credential: {secret: API_KEY}`,
	} {
		assert.Empty(t, secretHeaderFindings(t, node), name)
	}
}

func TestSecretHeaderFindingCanBeAllowedWithAReason(t *testing.T) {
	src := []byte(`name: fixture
entry: [call]
secrets:
  API_KEY: {environment: acme/prod}
nodes:
# lint:allow secret-header-unpinned — a vendor that offers no per-key host list
- id: call
  type: action
  uses: http/request@1
  with: {url: "https://api.example.com/v1", headers: {Authorization: "Bearer {{ secrets.API_KEY }}"}}
- id: done
  type: save_message
  args: {role: assistant, content: 'error {{ nodes.call.is_error }}'}
edges:
- {from: call, default: done}
`)
	wf, err := wfyaml.ParseWorkflow(src)
	require.NoError(t, err)
	assert.Empty(t, findingsOf(Check(Input{Workflow: wf, Source: src}), RuleSecretHeaderUnpinned))
}
