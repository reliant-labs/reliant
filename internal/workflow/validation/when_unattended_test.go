// Copyright (c) 2025 Reliant Labs
package validation

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func gateWorkflow(nodeType, args string) string {
	var extra string
	if nodeType == "ask_question" {
		extra = "      metadata: '{\"type\":\"ask_user\",\"questions\":[{\"question\":\"Roll back?\",\"options\":[{\"label\":\"Roll back\"}]}]}'\n"
	} else {
		extra = "      title: \"Open the fix PR?\"\n"
	}
	return fmt.Sprintf(`
name: gate
inputs:
  gate: {type: string, default: "wait"}
  wait_for: {type: string, default: "24h"}
entry: [g]
nodes:
  - id: g
    type: %s
    args:
%s%s`, nodeType, extra, args)
}

func gateFindings(t *testing.T, src string) (errs, warnings []*Error) {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(src))
	require.NoError(t, err)
	res := StaticAnalysis(wf, nil)
	return res.Errors(), res.Warnings()
}

func TestWhenUnattended_ValidGates(t *testing.T) {
	t.Parallel()
	for _, nodeType := range []string{"approval", "ask_question"} {
		for name, args := range map[string]string{
			"unset":                 "",
			"resolve, no timeout":   "      when_unattended: resolve\n",
			"wait with 72h":         "      when_unattended: wait\n      timeout: 72h\n",
			"wait with the cap":     "      when_unattended: wait\n      timeout: 168h\n",
			"templated wait, timed": "      when_unattended: \"{{ inputs.gate }}\"\n      timeout: \"{{ inputs.wait_for }}\"\n",
		} {
			t.Run(nodeType+"/"+name, func(t *testing.T) {
				t.Parallel()
				errs, warnings := gateFindings(t, gateWorkflow(nodeType, args))
				assert.Empty(t, messages(errs))
				assert.Empty(t, messages(warnings))
			})
		}
	}
}

func TestWhenUnattended_Refusals(t *testing.T) {
	t.Parallel()
	for _, nodeType := range []string{"approval", "ask_question"} {
		for name, tc := range map[string]struct{ args, finding string }{
			"an unknown value":         {"      when_unattended: later\n      timeout: 1h\n", "not one of resolve, wait"},
			"wait with no timeout":     {"      when_unattended: wait\n", "needs a timeout"},
			"templated, no timeout":    {"      when_unattended: \"{{ inputs.gate }}\"\n", "needs a timeout"},
			"wait past the cap":        {"      when_unattended: wait\n      timeout: 169h\n", "at most 168h"},
			"wait with a zero timeout": {"      when_unattended: wait\n      timeout: 0s\n", "positive timeout"},
			"wait, unparseable":        {"      when_unattended: wait\n      timeout: 3d\n", "invalid duration"},
		} {
			t.Run(nodeType+"/"+name, func(t *testing.T) {
				t.Parallel()
				errs, _ := gateFindings(t, gateWorkflow(nodeType, tc.args))
				assert.True(t, hasFinding(errs, tc.finding), "want an error containing %q: %v", tc.finding, messages(errs))
			})
		}
	}
}

// A timeout the runtime cannot parse waits the gate's default. That loads
// today, so outside a wait it is a warning, not a refusal.
func TestWhenUnattended_UnparseableTimeoutWithoutWaitWarns(t *testing.T) {
	t.Parallel()
	errs, warnings := gateFindings(t, gateWorkflow("approval", "      timeout: 3d\n"))
	assert.Empty(t, messages(errs))
	assert.True(t, hasFinding(warnings, "invalid duration"), "%v", messages(warnings))
}

func TestWhenUnattended_AsyncQuestionNeverWaits(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ args, finding string }{
		"when_unattended": {"      async: true\n      when_unattended: wait\n", "when_unattended applies only to a waiting ask_question"},
		"timeout":         {"      async: true\n      timeout: 1h\n", "timeout applies only to a waiting ask_question"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			errs, _ := gateFindings(t, gateWorkflow("ask_question", tc.args))
			assert.True(t, hasFinding(errs, tc.finding), "want an error containing %q: %v", tc.finding, messages(errs))
		})
	}
}
