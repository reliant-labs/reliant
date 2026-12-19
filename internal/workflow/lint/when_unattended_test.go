// Copyright (c) 2025 Reliant Labs
package lint

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// A human gate in a slot-bounded workflow holds a max_running slot only when
// it opts into when_unattended: wait (max_running bounds trigger-launched
// runs, which are unattended): then its timeout is its only bound.
func TestSlotUnboundedWaitReadsHumanGates(t *testing.T) {
	parse := func(src string) *reliantv1.Workflow {
		wf, err := wfyaml.ParseWorkflow([]byte(src))
		require.NoError(t, err)
		return wf
	}
	const head = `
name: investigate
concurrency: {max_running: 1}
entry: [gate]
nodes:
`
	for name, tc := range map[string]struct {
		gate string
		want int
	}{
		"an approval that resolves when unattended": {"- id: gate\n  type: approval\n  args: {title: 'Roll back'}\n", 0},
		"an approval that waits, with a timeout":    {"- id: gate\n  type: approval\n  args: {title: 'Roll back', timeout: 4h, when_unattended: wait}\n", 0},
		"an approval that waits, no timeout":        {"- id: gate\n  type: approval\n  args: {title: 'Roll back', when_unattended: wait}\n", 1},
		"a question that waits, no timeout": {
			"- id: gate\n  type: ask_question\n  args: {metadata: '{\"type\":\"ask_user\",\"questions\":[]}', when_unattended: wait}\n", 1,
		},
		"an async question": {
			"- id: gate\n  type: ask_question\n  args: {metadata: '{\"type\":\"ask_user\",\"questions\":[]}', async: true, when_unattended: wait}\n", 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := findingsOf(Check(Input{Workflow: parse(head + tc.gate)}), RuleSlotUnboundedWait)
			require.Len(t, got, tc.want, "%v", got)
			if tc.want == 1 {
				assert.Equal(t, "gate", got[0].Node)
				assert.Contains(t, got[0].Message, "when_unattended: wait")
			}
		})
	}

	t.Run("in a child", func(t *testing.T) {
		child := parse(`
name: rollback
entry: [ok]
nodes:
- id: ok
  type: approval
  args: {title: 'Roll back', when_unattended: wait}
`)
		wf := parse(`
name: investigate
concurrency: {max_running: 1}
entry: [rollback]
nodes:
- id: rollback
  type: workflow
  ref: project://rollback
`)
		got := findingsOf(Check(Input{Workflow: wf, LoadRef: func(string) (*reliantv1.Workflow, error) { return child, nil }}), RuleSlotUnboundedWait)
		require.Len(t, got, 1, "%v", got)
		assert.Equal(t, "rollback", got[0].Node)
		assert.Contains(t, got[0].Message, "project://rollback → ok")
	})

	t.Run("no slot, no finding", func(t *testing.T) {
		wf := parse("\nname: investigate\nentry: [gate]\nnodes:\n- id: gate\n  type: approval\n  args: {title: 'Roll back', when_unattended: wait}\n")
		assert.Empty(t, findingsOf(Check(Input{Workflow: wf}), RuleSlotUnboundedWait))
	})
}
