// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"testing"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const toleratedSourceSrc = `
name: optional-source
entry: [src]
nodes:
  - id: src
    tolerate_failure: %v
    %s
  - id: next
    type: compute
    outputs: {n: "{{ 1 }}"}
edges:
  - from: src
    cases:
      - to: next
        condition: "%s"
`

const toleratedInlineBody = `
    inline:
      entry: [a]
      outputs: {%s: "{{ 'x' }}"}
      nodes:
        - id: a
          type: compute
          outputs: {n: "{{ 1 }}"}`

// reliant#4747: whatever its type, a node that tolerates failure has
// nodes.<id>.failed and nodes.<id>.error when it failed, so a later step may
// read them. It has neither when it succeeded, so an unguarded read is refused.
func TestToleratedFailureOutputs_CanBeReadWithAGuard(t *testing.T) {
	check := func(t *testing.T, tolerate bool, node, condition string) []*Error {
		t.Helper()
		wf, err := wfyaml.ParseWorkflow([]byte(fmt.Sprintf(toleratedSourceSrc, tolerate, node, condition)))
		require.NoError(t, err)
		return StaticAnalysis(wf, nil).Errors()
	}
	for name, node := range map[string]string{
		"action":   "type: action\n    uses: http/request@1\n    with: {url: 'https://example.com', method: GET}",
		"run":      "type: run\n    command: \"true\"",
		"compute":  "type: compute\n    outputs: {n: \"{{ 1 }}\"}",
		"message":  "type: save_message\n    args: {role: assistant, content: hi}",
		"loop":     "type: loop\n    while: \"iter.iteration < 1\"" + fmt.Sprintf(toleratedInlineBody, "n"),
		"workflow": "type: workflow" + fmt.Sprintf(toleratedInlineBody, "n"),
	} {
		t.Run(name, func(t *testing.T) {
			for _, guarded := range []string{
				"nodes.src.?failed.orValue(false)",
				"nodes.src.?error.orValue('') != ''",
				"has(nodes.src.failed) && nodes.src.failed",
			} {
				errs := check(t, true, node, guarded)
				assert.Empty(t, errs, "%s: %v", guarded, messages(errs))
				assert.NotEmpty(t, check(t, false, node, guarded), "%s on a node that does not tolerate failure", guarded)
			}
			for _, unguarded := range []string{"nodes.src.failed", "nodes.src.error != ''"} {
				errs := check(t, true, node, unguarded)
				require.Len(t, errs, 1, "%s: %v", unguarded, messages(errs))
				assert.Contains(t, errs[0].Message, "exists only when node 'src' failed")
			}
		})
	}

	// An output the node declares itself stays that output.
	own := "type: workflow" + fmt.Sprintf(toleratedInlineBody, "failed")
	errs := check(t, true, own, "nodes.src.failed == 'x'")
	assert.Empty(t, errs, "%v", messages(errs))

	// The node's own save_message is written only when it succeeded.
	saves := "type: run\n    command: \"true\"\n    save_message: {role: assistant, content: \"{{ output.error }}\"}"
	errs = check(t, true, saves, "true")
	require.Len(t, errs, 1, "%v", messages(errs))
	assert.Contains(t, errs[0].Message, "output.error exists only when node 'src' failed")
}
