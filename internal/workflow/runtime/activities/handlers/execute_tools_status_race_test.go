// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
)

// endedMeanwhileStore runs between once, after the transaction that ends a call
// has read the call's row and before it writes, and counts those reads.
type endedMeanwhileStore struct {
	ExecuteToolsStore
	between func()
	reads   int
}

func (s *endedMeanwhileStore) GetToolCall(ctx context.Context, id string) (*core.ToolCall, error) {
	call, err := s.ExecuteToolsStore.GetToolCall(ctx, id)
	s.reads++
	if s.reads == 1 {
		s.between()
	}
	return call, err
}

// The transaction that ends a call works on the row as it was when it began. A
// user's stop committed after that ends it with 40001; run again, it sees the
// stop, which stays the call's end, and writes the one result.
func TestTerminalWrite_AStopCommittedAfterItsReadStays(t *testing.T) {
	t.Parallel()
	f := setupDurableStatusFixture(t)
	defer f.h.Cleanup()
	ctx := context.Background()
	rows := rowreads.WithRepo(f.h.Repo())
	id := newToolCallID()
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, db.UpsertToolCallStatus(ctx, rows, &core.ToolCall{
		ID: id, ChatID: f.chatID, ToolName: "shell", Status: core.ToolCallStatusExecuting,
		StartedAt: &now, RequestedAt: now, CreatedAt: now, UpdatedAt: now,
	}))
	stopped := now.Add(time.Second)
	repo := &endedMeanwhileStore{ExecuteToolsStore: rows, between: func() {
		require.NoError(t, db.UpsertToolCallStatus(ctx, rows, &core.ToolCall{
			ID: id, ChatID: f.chatID, ToolName: "shell", Status: core.ToolCallStatusCancelled,
			ErrorMessage: ptr.Of("stopped by the user"), CompletedAt: &stopped, RequestedAt: now, CreatedAt: now, UpdatedAt: stopped,
		}))
	}}
	a := &ExecuteToolsActivity{repo: repo, toolCalls: toolCallsOf(f.h.Repo())}
	tec := &toolExecutionContext{chatID: f.chatID, thread: f.chatID, toolName: "shell", toolCallID: id}
	ended := now.Add(2 * time.Second)

	a.upsertTerminalToolCall(ctx, tec, core.ToolCallStatusCompleted, toolCallUpsertOpts{completedAt: &ended}, &toolCallResultWrite{content: "the real output"})

	assert.Equal(t, 2, repo.reads, "the first run ends with a serialization failure, the second one commits")
	call, err := rows.GetToolCall(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, core.ToolCallStatusCancelled, call.Status)
	require.NotNil(t, call.CompletedAt)
	assert.True(t, call.CompletedAt.Equal(stopped), "completed_at %s, want the stop's %s", call.CompletedAt, stopped)
	assert.Equal(t, ptr.Of("stopped by the user"), call.ErrorMessage)
	assert.Equal(t, "the real output", getToolCallResult(t, f.h, id).Content)
	var results int
	require.NoError(t, f.h.DB().QueryRowContext(ctx, `SELECT count(*) FROM tool_call_results WHERE tool_call_id = $1`, id).Scan(&results))
	assert.Equal(t, 1, results)
}
