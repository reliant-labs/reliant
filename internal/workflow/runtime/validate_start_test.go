// Copyright (c) 2026 Reliant Labs
package runtime

import (
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/workflow/validation"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// The node that failed every run of a definition that had passed validation:
// `item` was read at the run's start. An engine that reads observe early, as
// that one did, refuses it by name and expression, at any depth.
func TestAddStartFindings_RefusesWhatEveryRunReadsTooEarly(t *testing.T) {
	t.Parallel()
	const definition = `
name: pr-live
entry: [pcheck]
nodes:
  - id: pcheck
    type: run
    timeout: 60m
    command: echo ok
    observe: %[1]s
  - id: fixloop
    type: loop
    while: iter.iteration < 1
    inline:
      entry: [check]
      nodes:
        - id: check
          type: run
          timeout: 80m
          command: echo ok
          observe: %[1]s
edges:
  - {from: pcheck, default: fixloop}
`
	wf, err := wfyaml.ParseWorkflow([]byte(fmt.Sprintf(definition, observeItemBlock)))
	require.NoError(t, err)

	readsObserveEarly := maps.Clone(runtimeEvaluatedNodeKeys)
	delete(readsObserveEarly, "observe")
	result := validation.StaticAnalysisWithOptions(wf, nil)
	require.False(t, result.HasErrors(), "static analysis passes it: %v", result.Errors())
	addStartFindings(wf, result, readsObserveEarly)

	var got []string
	for _, e := range result.Errors() {
		got = append(got, e.Error())
	}
	require.Len(t, got, 4, "step and why, on each node")
	assert.Contains(t, got[0], "pr-live.nodes.[0](pcheck).observe.events.[0].attributes.step: ")
	assert.Contains(t, got[0], "{{ item.?step.orValue(null) }}")
	assert.Contains(t, got[0], "undeclared reference to 'item'")
	assert.Contains(t, got[2], "pr-live.nodes.[1](fixloop).inline.nodes.[0](check).observe.events.[0].attributes.step: ")

	// The engine as it is leaves observe for the node's end: nothing to refuse.
	result = validation.StaticAnalysisWithOptions(wf, nil)
	AddStartFindings(wf, result)
	assert.False(t, result.HasErrors(), "%v", result.Errors())
}

func TestValidateYAMLResult_RunsTheStartStep(t *testing.T) {
	t.Parallel()
	const definition = `
name: start
description: %q
inputs:
  repo: {type: string, required: true}
  opts: {type: object, default: {}}
entry: [only]
nodes:
  - {id: only, type: run, timeout: 1m, command: "echo {{ inputs.repo.split('/')[1] }}"}
`
	for name, tc := range map[string]struct {
		description string
		errors      []string
		warnings    []string
	}{
		"nothing to say": {description: "for {{ inputs.repo }} at {{ workflow.path }}"},
		"does not compile": {
			description: "{{ item.name }}",
			errors:      []string{"start.description: {{ item.name }}", "undeclared reference to 'item'"},
		},
		"a required input is missing": {
			description: "{{ inputs.repo.split('/')[1] }}",
			warnings:    []string{"start.description: {{ inputs.repo.split('/')[1] }}", "fails with the inputs' defaults"},
		},
		"a value failure does not hide a compile failure": {
			description: "{{ inputs.opts.region }} {{ item.name }}",
			errors:      []string{"{{ item.name }}"},
			warnings:    []string{"{{ inputs.opts.region }}"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			result, err := ValidateYAMLResult([]byte(fmt.Sprintf(definition, tc.description)), nil)
			require.NoError(t, err)
			check := func(kind string, found []*validation.Error, want []string) {
				var text []string
				for _, e := range found {
					text = append(text, e.Error())
				}
				if len(want) == 0 {
					assert.Empty(t, text, kind)
					return
				}
				assert.Len(t, text, 1, kind)
				for _, w := range want {
					assert.Contains(t, strings.Join(text, "\n"), w, kind)
				}
			}
			check("errors", result.Errors(), tc.errors)
			check("warnings", result.Warnings(), tc.warnings)
		})
	}
}
