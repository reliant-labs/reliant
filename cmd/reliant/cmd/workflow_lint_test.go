// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/lint"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workflow with max_running whose command has no timeout: validation
// alone passes it; lint, run inside `workflow validate`, fails it.
const slotHoldingWorkflow = `name: gate
concurrency: {max_running: 1}
entry: [gate]
nodes:
%s- id: gate
  type: run
  args: {command: 'task ci; echo {{ nodes.gate.exit_code }}'}
`

func writeLintWorkflow(t *testing.T, body string) (dir, path string) {
	t.Helper()
	dir = filepath.Join(t.TempDir(), ".reliant", "workflows")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	path = filepath.Join(dir, "gate.yaml")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	return dir, path
}

func TestValidateFailsOnALintError(t *testing.T) {
	dir, path := writeLintWorkflow(t, fmt.Sprintf(slotHoldingWorkflow, ""))
	res := validateWorkflowFile(path, dir)
	assert.Empty(t, res.Errors, "the definition itself validates")
	assert.False(t, res.Valid, "a lint error fails validate")
	var rules []string
	for _, f := range res.Lint {
		rules = append(rules, f.Rule)
	}
	assert.Contains(t, rules, lint.RuleSlotUnboundedWait)
}

func TestValidatePassesAnAllowedFinding(t *testing.T) {
	dir, path := writeLintWorkflow(t, fmt.Sprintf(slotHoldingWorkflow, "# lint:allow slot-unbounded-wait — fixture: the gate bounds itself with timeout(1)\n"))
	res := validateWorkflowFile(path, dir)
	assert.True(t, res.Valid, "%v %v", res.Errors, res.Lint)
	assert.False(t, lint.HasErrors(res.Lint))
}

func TestWorkflowLintExitsNonZeroOnAnError(t *testing.T) {
	dir, _ := writeLintWorkflow(t, fmt.Sprintf(slotHoldingWorkflow, ""))
	require.ErrorContains(t, runWorkflowLint(nil, dir, true), "lint failed")
	dir, _ = writeLintWorkflow(t, fmt.Sprintf(slotHoldingWorkflow, "# lint:allow slot-unbounded-wait — fixture\n"))
	require.NoError(t, runWorkflowLint(nil, dir, true))
}

// A builtin with one closing paren removed from a template no longer
// compiles: lint reports it as a template-syntax error (it used to print ✓
// and "0 lint error(s)"), and exits non-zero, while validate reports it once.
func TestWorkflowLintFailsATemplateThatDoesNotParse(t *testing.T) {
	src, err := builtin.BuiltinWorkflowsFS.ReadFile("autopilot-runbook-ingest.yaml")
	require.NoError(t, err)
	const closing = "})))))))))))))) }}"
	require.Equal(t, 1, strings.Count(string(src), closing), "the fixture edit no longer matches the builtin")
	broken := strings.Replace(string(src), closing, "}))))))))))))) }}", 1)

	layout, err := workflowref.BuiltinLayout()
	require.NoError(t, err)
	assert.Empty(t, lintWorkflowSource(src, layout), "the builtin itself lints clean")
	var syntax []lint.Finding
	for _, f := range lintWorkflowSource([]byte(broken), layout) {
		if f.Rule == lint.RuleTemplateSyntax {
			syntax = append(syntax, f)
		}
	}
	require.Len(t, syntax, 1)
	assert.Equal(t, lint.SeverityError, syntax[0].Severity)
	assert.Equal(t, "ingest.draft", syntax[0].Node)
	assert.Contains(t, syntax[0].Message, "outputs.checked: CEL syntax error")

	dir, path := writeLintWorkflow(t, broken)
	require.ErrorContains(t, runWorkflowLint([]string{path}, dir, true), "lint failed")

	res := validateWorkflowFile(path, dir)
	assert.False(t, res.Valid)
	assert.NotEmpty(t, res.Errors, "validation reports the syntax error")
	for _, f := range res.Lint {
		assert.NotEqual(t, lint.RuleTemplateSyntax, f.Rule, "validate does not repeat it as a lint finding")
	}
}
