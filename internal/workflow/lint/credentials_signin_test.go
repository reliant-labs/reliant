// Copyright (c) 2026 Reliant Labs

package lint

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// Gemini CLI, Cursor Agent and Copilot CLI under credentials: none: the sandbox
// hides their sign-ins, so they run signed out. One warning names every such
// CLI the command calls, bare or by a path; a comment, an echoed word,
// `gh copilot` (a gh subcommand) or credentials: inherit is clean.
func TestCredentialsNoneWarnsVendorCLIsRunSignedOut(t *testing.T) {
	src := func(credentials, command string) Input {
		wf, err := wfyaml.ParseWorkflow([]byte(`name: fixture
entry: [review]
nodes:
- id: review
  type: run
  timeout: 15m
  args:
    credentials: ` + credentials + `
    command: |
` + command + `
- id: done
  type: save_message
  args: {role: assistant, content: 'exit {{ nodes.review.exit_code }}'}
edges:
- {from: review, default: done}
`))
		require.NoError(t, err)
		return Input{Workflow: wf}
	}
	all := "      gemini -p 'Review the diff' > review.md\n      ~/.local/bin/cursor-agent -p 'Summarise it' >> review.md\n" +
		"      if test -s review.md; then\n        copilot -p 'Check it'\n      fi"

	got := findingsOf(Check(src("none", all)), RuleCredentialsNoneSignIn)
	require.Len(t, got, 1)
	assert.Equal(t, SeverityWarning, got[0].Severity)
	assert.Equal(t, "credentials: none hides ~/.copilot, ~/.cursor/cli-config.json, ~/.cursor/mcp.json and ~/.config/cursor, ~/.gemini from the command, so copilot, cursor-agent, gemini run signed out", got[0].Message)
	assert.Equal(t, "run it with credentials: inherit (the CLI then uses its sign-in on the machine)", got[0].Fix)

	one := findingsOf(Check(src("none", "      copilot -p 'Review the diff'")), RuleCredentialsNoneSignIn)
	require.Len(t, one, 1)
	assert.Equal(t, "credentials: none hides ~/.copilot from the command, so copilot runs signed out", one[0].Message)

	assert.Empty(t, findingsOf(Check(src("inherit", all)), RuleCredentialsNoneSignIn))
	assert.Empty(t, findingsOf(Check(src("none", "      # gemini is not called here\n      echo 'run gemini later'")), RuleCredentialsNoneSignIn))
	assert.Empty(t, findingsOf(Check(src("none", "      gh copilot suggest 'undo a commit'\n      x=$(gh copilot explain ls)")), RuleCredentialsNoneSignIn))
}
