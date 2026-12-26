// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func askQuestionWorkflow(args string) string {
	return fmt.Sprintf(`
name: aq
inputs:
  pr: {type: string, default: "org/repo#1"}
  mode: {type: string, default: "ask"}
entry: [ask]
nodes:
  - id: ask
    type: ask_question
    args:
      metadata: '{"type":"ask_user","questions":[{"question":"Merge it?","options":[{"label":"Approve"}]}]}'
%s
`, args)
}

func TestAskQuestionValidation_AsyncArgsAreClean(t *testing.T) {
	for name, args := range map[string]string{
		"blocking":           "",
		"async, no key":      "      async: true\n",
		"async keyed ask":    "      async: true\n      key: \"pr:{{ inputs.pr }}:review\"\n",
		"templated mode":     "      async: true\n      key: \"pr:{{ inputs.pr }}\"\n      mode: \"{{ inputs.mode }}\"\n      withdraw_reason: \"The head moved.\"\n",
		"get by key":         "      async: true\n      key: k\n      mode: get\n",
		"withdraw by key":    "      async: true\n      key: k\n      mode: withdraw\n      withdraw_reason: moot\n",
		"templated async":    "      async: \"{{ inputs.mode == 'ask' }}\"\n      key: k\n",
		"on_answer record":   "      async: true\n      on_answer: record\n",
		"on_answer continue": "      async: true\n      key: k\n      on_answer: continue\n",
	} {
		t.Run(name, func(t *testing.T) {
			assert.Empty(t, computeFindings(t, askQuestionWorkflow(args)))
		})
	}
}

func TestAskQuestionValidation_Refusals(t *testing.T) {
	long := ""
	for i := 0; i < 257; i++ {
		long += "k"
	}
	for name, tc := range map[string]struct{ args, finding string }{
		"an unknown mode":      {"      async: true\n      key: k\n      mode: delete\n", "not one of ask, get, withdraw"},
		"get with no key":      {"      async: true\n      mode: get\n", "has none"},
		"withdraw, no key":     {"      async: true\n      mode: withdraw\n", "has none"},
		"a key, not async":     {"      key: k\n", "only to an async ask_question"},
		"a mode, not async":    {"      async: false\n      mode: ask\n", "only to an async ask_question"},
		"a too-long key":       {"      async: true\n      key: " + long + "\n", "at most 256"},
		"on_answer, not async": {"      on_answer: continue\n", "only to an async ask_question"},
		"on_answer unknown":    {"      async: true\n      on_answer: resume\n", "not one of record, continue"},
	} {
		t.Run(name, func(t *testing.T) {
			errs := computeFindings(t, askQuestionWorkflow(tc.args))
			assert.True(t, hasFinding(errs, tc.finding), "want a finding containing %q: %v", tc.finding, messages(errs))
		})
	}
}

// on_answer is fixed when a question is posted, so a get or withdraw node's
// says nothing: a warning, not an error.
func TestAskQuestionValidation_OnAnswerWithoutPostingWarns(t *testing.T) {
	wf, err := wfyaml.ParseWorkflow([]byte(askQuestionWorkflow("      async: true\n      key: k\n      mode: get\n      on_answer: continue\n")))
	require.NoError(t, err)
	result := StaticAnalysis(wf, nil)
	assert.Empty(t, result.Errors())
	assert.True(t, hasFinding(result.Warnings(), "on_answer is fixed when the question is posted"), "%v", messages(result.Warnings()))
}

// An async ask_question waits for nobody, so a failure handler may ask one.
func TestOnFailure_AsyncAskQuestionIsAllowed(t *testing.T) {
	src := `
name: guarded
entry: [work]
nodes:
  - id: work
    type: compute
    outputs: {n: "{{ 1 }}"}
on_failure:
  entry: [ask]
  nodes:
    - id: ask
      type: ask_question
      args:
        async: true
        metadata: '{"type":"ask_user","questions":[{"question":"The run failed. Retry?"}]}'
`
	assert.Empty(t, computeFindings(t, src))

	blocking := `
name: guarded
entry: [work]
nodes:
  - id: work
    type: compute
    outputs: {n: "{{ 1 }}"}
on_failure:
  entry: [ask]
  nodes:
    - id: ask
      type: ask_question
      args:
        metadata: '{"type":"ask_user","questions":[{"question":"Retry?"}]}'
`
	errs := computeFindings(t, blocking)
	assert.True(t, hasFinding(errs, "nobody is answering"), "%v", messages(errs))
}
