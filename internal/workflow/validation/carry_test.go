// Copyright (c) 2026 Reliant Labs
package validation

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

const carryBase = `
name: carried
%s
entry: [pick]
nodes:
  - id: pick
    type: compute
    outputs:
      cursor: "%s"
  - id: maybe
    type: compute
    condition: "inputs.x == 1"
    outputs:
      seen: "{{ 1 }}"
inputs:
  x: {type: integer, default: 0}
edges:
  - from: pick
    default: maybe
`

func carrySrc(head, pick string) string { return fmt.Sprintf(carryBase, head, pick) }

const guardedCarry = `concurrency: {max_running: 1}
carry:
  cursor: "{{ nodes.?pick.?cursor.orValue(previous.?carry.?cursor.orValue('')) }}"
  status: "{{ run.status }}"
  failed_at: "{{ failure.node_id }}"`

// carryFindings is every finding, warnings included.
func carryFindings(t *testing.T, src string) []*Error {
	t.Helper()
	wf, err := wfyaml.ParseWorkflow([]byte(src))
	require.NoError(t, err)
	return StaticAnalysis(wf, nil).All()
}

func errorsOnly(errs []*Error) []*Error {
	var out []*Error
	for _, e := range errs {
		if e.Severity == SeverityError {
			out = append(out, e)
		}
	}
	return out
}

// A carry whose reads are guarded is valid, and its nodes may read previous
// guarded too.
func TestCarry_GuardedReadsAreValid(t *testing.T) {
	errs := carryFindings(t, carrySrc(guardedCarry, "{{ previous.?carry.?cursor.orValue('start') }}"))
	assert.Empty(t, errorsOnly(errs), "%v", messages(errs))
	assert.False(t, hasFinding(errs, "may run several at once"), "max_running: 1 needs no warning")
}

// previous may be absent anywhere it is read, and a carry template sees no
// node guaranteed to have run (the run may have failed anywhere).
func TestCarry_UnguardedReadsAreErrors(t *testing.T) {
	for name, tc := range map[string]struct{ head, pick, want string }{
		"previous in a node":     {guardedCarry, "{{ previous.carry.cursor }}", "previous.carry"},
		"previous fields":        {guardedCarry, "{{ previous.status }}", "previous.status"},
		"previous in carry":      {"carry:\n  n: \"{{ previous.?carry.?n.orValue(0) + previous.revision }}\"", "{{ 1 }}", "previous.revision"},
		"a node in carry":        {"carry:\n  cursor: \"{{ nodes.pick.cursor }}\"", "{{ 1 }}", "nodes.pick"},
		"previous without carry": {"", "{{ previous.?carry.?cursor.orValue('') }}", "previous"},
	} {
		t.Run(name, func(t *testing.T) {
			errs := errorsOnly(computeFindings(t, carrySrc(tc.head, tc.pick)))
			assert.True(t, hasFinding(errs, tc.want), "want a finding naming %s, got %v", tc.want, messages(errs))
		})
	}
}

func TestCarry_Shape(t *testing.T) {
	keys := make([]string, 51)
	for i := range keys {
		keys[i] = fmt.Sprintf("  k%d: \"{{ 1 }}\"", i)
	}
	for name, tc := range map[string]struct{ head, want string }{
		"too many keys":           {"carry:\n" + strings.Join(keys, "\n"), "at most 50"},
		"a bad key":               {"carry:\n  Cursor: \"{{ 1 }}\"", "lower-case identifier"},
		"an empty template":       {"carry:\n  cursor: \"\"", "needs a template"},
		"a version without carry": {"carry_version: v2", "declares no carry"},
		"a bad version":           {"carry_version: 'v 2'\ncarry:\n  n: \"{{ 1 }}\"", "carry_version is 1 to 64"},
	} {
		t.Run(name, func(t *testing.T) {
			errs := errorsOnly(computeFindings(t, carrySrc(tc.head, "{{ 1 }}")))
			assert.True(t, hasFinding(errs, tc.want), "want %q, got %v", tc.want, messages(errs))
		})
	}
	// Without max_running: 1, a warning, not an error.
	errs := carryFindings(t, carrySrc("carry:\n  n: \"{{ previous.?carry.?n.orValue(0) + 1 }}\"", "{{ 1 }}"))
	assert.Empty(t, errorsOnly(errs), "%v", messages(errs))
	assert.True(t, hasFinding(errs, "may run several at once"))
}
