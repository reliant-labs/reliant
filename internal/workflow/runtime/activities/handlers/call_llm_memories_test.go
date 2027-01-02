package handlers

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

func TestGetSystemPrompts_ContainsBasePrompt(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	prompts := activity.getSystemPrompts(nil, "/tmp/project", "", nil, nil, nil, true, false)
	require.NotEmpty(t, prompts)
	prompt := prompts[0]

	require.Contains(t, prompt, "You are Reliant")
}

// Parallel agents share a checkout, so a single `git checkout` or `git stash`
// by one agent silently reverts every other agent's uncommitted work. Naming
// the specific commands matters: "be careful of other's work" alone does not
// stop a model reaching for stash to clear a dirty tree before a build.
func TestGetSystemPrompts_WarnsAgainstDestructiveGitCommands(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	prompt := activity.getSystemPrompts(nil, "/tmp/project", "", nil, nil, nil, true, false)[0]

	require.Contains(t, prompt, "git checkout")
	require.Contains(t, prompt, "git stash")
}

func TestGetSystemPrompts_DoesNotContainMemories(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	cfg := &projectconfig.Config{
		GlobalMemoryMD:  "global memory",
		ProjectMemoryMD: "project memory",
	}

	prompts := activity.getSystemPrompts(nil, "/tmp/project", "", cfg, nil, nil, true, false)
	require.NotEmpty(t, prompts)
	prompt := prompts[0]

	require.NotContains(t, prompt, "global memory")
	require.NotContains(t, prompt, "project memory")
	require.NotContains(t, prompt, "User defined rules")
}

func TestFormatStoredMemories_EmptyWhenNoStoredMemories(t *testing.T) {
	t.Parallel()

	require.Equal(t, "", formatStoredMemories(nil))
	require.Equal(t, "", formatStoredMemories(&projectconfig.Config{}))
}

func TestFormatStoredMemories_StandaloneFormat(t *testing.T) {
	t.Parallel()

	cfg := &projectconfig.Config{
		GlobalMemoryMD:  "global memory",
		ProjectMemoryMD: "project memory",
	}
	result := formatStoredMemories(cfg)

	require.Contains(t, result, "# User defined rules, memories, and context")
	require.Contains(t, result, "## Global Context\n\nglobal memory")
	require.Contains(t, result, "## Project Context\n\nproject memory")
	// Should not start with newlines (standalone format, not appended)
	require.NotEqual(t, '\n', rune(result[0]))
}

func TestFormatStoredMemories_ProducesSystemMessage(t *testing.T) {
	t.Parallel()

	cfg := &projectconfig.Config{
		GlobalMemoryMD: "test memory",
	}
	content := formatStoredMemories(cfg)
	require.NotEmpty(t, content)

	msg := message.Message{
		Role:  message.System,
		Parts: []message.ContentPart{message.TextContent{Text: content}},
	}
	require.Equal(t, message.System, msg.Role)
	require.Contains(t, msg.Content().Text, "test memory")
}

func TestFormatRepoMemoryMessages_Empty(t *testing.T) {
	t.Parallel()

	for _, memories := range []map[string]string{nil, {}, {"api": "", "web": "  "}} {
		msgs, omitted := formatRepoMemoryMessages(memories, repoMemoryBudgetChars(272_000))
		require.Nil(t, msgs)
		require.Nil(t, omitted)
	}
}

func TestFormatRepoMemoryMessages_SortedByName(t *testing.T) {
	t.Parallel()

	msgs, omitted := formatRepoMemoryMessages(map[string]string{
		"forge":         "forge context",
		"api":           "api context",
		"control-plane": "cp context",
	}, repoMemoryBudgetChars(272_000))
	require.Empty(t, omitted)
	require.Len(t, msgs, 3)

	// Verify sorted order: api, control-plane, forge
	require.Contains(t, msgs[0].Content().Text, "<system-memory repo=api>")
	require.Contains(t, msgs[0].Content().Text, "api context")
	require.Contains(t, msgs[1].Content().Text, "<system-memory repo=control-plane>")
	require.Contains(t, msgs[1].Content().Text, "cp context")
	require.Contains(t, msgs[2].Content().Text, "<system-memory repo=forge>")
	require.Contains(t, msgs[2].Content().Text, "forge context")

	// All should be system role
	for _, msg := range msgs {
		require.Equal(t, message.System, msg.Role)
	}
}

// A thread that does not know its working directory INVENTS one. Measured
// across two forge-one-shot runs: ten of fifteen spawned units issued reads
// against `/path/to/project/...` — a placeholder neither reliant nor forge
// ever emits — for eighteen File-not-found errors before recovering.
//
// A spawned unit starts with no history, so the system prompt is the only
// place the path appears. It must therefore read as the ANSWER to "where do
// I open this file", not as provenance.
func TestGetSystemPrompts_StatesWorkingDirectoryAsTheProjectRoot(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}

	t.Run("project path when no worktree", func(t *testing.T) {
		prompt := activity.getSystemPrompts(nil, "/srv/checkout/acme", "", nil, nil, nil, true, false)[0]

		require.Contains(t, prompt, "/srv/checkout/acme",
			"the absolute working directory must appear verbatim — it is the only place a spawned unit can learn it")
		require.Contains(t, prompt, "relative path",
			"the prompt must say what relative paths resolve against, or the model guesses a prefix")
		require.Contains(t, prompt, "/path/to/project",
			"naming the placeholder is what makes the instruction actionable — this is the exact string the runs produced")
	})

	t.Run("worktree path wins when the chat is bound to one", func(t *testing.T) {
		prompt := activity.getSystemPrompts(nil, "/srv/checkout/acme", "/srv/worktrees/feature-x", nil, nil, nil, true, false)[0]

		require.Contains(t, prompt, "/srv/worktrees/feature-x",
			"a chat bound to a worktree works in the worktree, and the prompt must name that path")
	})
}

func TestSystemPrompt_TellsAgentsToKeepScratchOutsideTheWorkspaceRoot(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	with := activity.getSystemPrompts(nil, "/tmp/project", "", nil, nil, nil, true, false)[0]
	if !strings.Contains(with, "Keep scratch files") || !strings.Contains(with, "outside this directory") {
		t.Fatalf("the prompt must steer scratch away from the workspace root:\n%s", with)
	}
	none := activity.getSystemPrompts(nil, "", "", nil, nil, nil, true, false)[0]
	if strings.Contains(none, "Keep scratch files") {
		t.Fatal("with no working directory there is no root to keep scratch out of")
	}
}

// Scratch an agent still needs goes in a per-chat directory under the home,
// never /tmp, which a cloud machine empties on every restart
// (control-plane#2845).
func TestSystemPrompt_PointsScratchAtAPersistentPerChatDirectory(t *testing.T) {
	t.Parallel()

	activity := &CallLLMActivity{}
	chat := &db.Chat{ID: "chat-123"}
	prompt := activity.getSystemPrompts(chat, "/srv/checkout/acme", "", nil, nil, nil, true, false)[0]
	if !strings.Contains(prompt, "~/.reliant/scratch/chat-123/") {
		t.Fatalf("the prompt must name the chat's scratch directory:\n%s", prompt)
	}
	if !strings.Contains(prompt, "/tmp does not") {
		t.Fatalf("the prompt must say /tmp is wiped on restart:\n%s", prompt)
	}
	if strings.Contains(prompt, "e.g. under /tmp") {
		t.Fatalf("the prompt must not steer scratch to /tmp:\n%s", prompt)
	}
}
