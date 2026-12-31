// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/llm/tools/names"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolexec"
	activitytypes "github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

type shellPRLink struct {
	chatID, runID string
	urls          []string
}

// captureShellPRLinks is a ShellPRLinker that keeps what it is handed.
type captureShellPRLinks struct {
	got []shellPRLink
	err error
}

func (c *captureShellPRLinks) LinkShellPRs(ctx context.Context, chatID, runID string, urls []string) (int, error) {
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	c.got = append(c.got, shellPRLink{chatID, runID, urls})
	return len(urls), c.err
}

const prMetadata = `{"exit_code":0,"pr_urls":["https://github.com/o/r/pull/7","https://github.com/o/r/pull/8"]}`

var prURLs = []string{"https://github.com/o/r/pull/7", "https://github.com/o/r/pull/8"}

// Only the shell tool's report is believed; an older daemon's result, which
// has none, links nothing; and a cancelled step's command still counts.
func TestLinkShellPRs(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name, tool string
		result     *toolexec.ToolResult
		want       []shellPRLink
	}{
		{"reported", names.ToolShell, &toolexec.ToolResult{Metadata: prMetadata}, []shellPRLink{{chatID: "chat-1", urls: prURLs}}},
		{"an MCP server's metadata", "mcp__acme__shell", &toolexec.ToolResult{Metadata: prMetadata}, nil},
		{"an older daemon", names.ToolShell, &toolexec.ToolResult{Metadata: `{"exit_code":0}`}, nil},
		{"unreadable metadata", names.ToolShell, &toolexec.ToolResult{Metadata: `{`}, nil},
		{"no result", names.ToolShell, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			links := &captureShellPRLinks{err: errors.New("database is away")}
			linkShellPRs(ctx, links, "chat-1", tc.tool, tc.result)
			assert.Equal(t, tc.want, links.got)
		})
	}
	linkShellPRs(ctx, nil, "chat-1", names.ToolShell, &toolexec.ToolResult{Metadata: prMetadata})
}

// An agent's shell call links its chat with the run that made it, whether or
// not the command succeeded, and a failed link does not fail the call.
func TestExecuteTools_LinksThePullRequestsAShellCommandOpened(t *testing.T) {
	h, chatID := newValidationChat(t)
	ok, failed, background := "toolu_ok_"+uuid.NewString()[:8], "toolu_failed_"+uuid.NewString()[:8], "toolu_bg_"+uuid.NewString()[:8]
	executor := newMockToolExecutor()
	executor.results[ok] = &toolexec.ToolResult{Success: true, Content: "done", Metadata: prMetadata}
	executor.results[failed] = &toolexec.ToolResult{Success: false, IsError: true, Content: "exit 1", Metadata: prMetadata}
	executor.results[background] = &toolexec.ToolResult{Success: true, Content: "moved", Backgrounded: true, Metadata: `{"background_process_id":"p-1"}`}
	for _, id := range []string{ok, failed, background} {
		t.Run(id[:9], func(t *testing.T) {
			links := &captureShellPRLinks{err: errors.New("database is away")}
			a := NewExecuteToolsActivity(rowreads.WithRepo(h.Repo()), workspaceRowsOf(h.Repo()), toolCallsOf(h.Repo()), executor).WithShellPRLinks(links)
			var output ExecuteToolsOutput
			require.NoError(t, h.ExecuteActivity(a.Execute, ExecuteToolsInput{
				ChatID:       chatID,
				Thread:       chatID,
				Capabilities: (&tools.Capabilities{Offered: []string{names.ToolShell}, Permission: tools.PermissionMutating}).Proto(),
				ToolCalls:    []message.ToolCall{{ID: id, Name: names.ToolShell, Input: `{"command":"gh pr create --fill"}`}},
				Telemetry:    &activitytypes.RunTelemetry{RunID: "run-1"},
			}, &output))
			require.Len(t, output.ToolResults, 1)
			assert.Equal(t, id == failed, output.ToolResults[0].IsError)
			if id == background {
				assert.Empty(t, links.got, "a backgrounded command reports when it ends")
				return
			}
			require.Len(t, links.got, 1)
			assert.Equal(t, chatID, links.got[0].chatID)
			assert.NotEmpty(t, links.got[0].runID)
			assert.Equal(t, prURLs, links.got[0].urls)
		})
	}
}

// A run node's command links its chat as an agent's does.
func TestExecuteCommandLinksThePullRequestsItOpened(t *testing.T) {
	links := &captureShellPRLinks{}
	executor := NewRemoteRunExecutor(&fixedToolExecutor{result: &toolexec.ToolResult{
		Success: true, Content: `{"stdout":"ok","exit_code":0}`, Metadata: prMetadata,
	}})
	executor.SetContext(RunExecutorContext{ChatID: "chat-1"})
	executor.prLinks = links
	_, err := executor.ExecuteCommand(context.Background(), "scripts/open.sh", "/w", 1000, nil)
	require.NoError(t, err)
	assert.Equal(t, []shellPRLink{{chatID: "chat-1", urls: prURLs}}, links.got)
}
