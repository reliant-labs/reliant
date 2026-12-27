// Copyright (c) 2026 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// backgroundStopRouter models the daemon's process table: only the addressed
// process on its owning machine can be stopped.
type backgroundStopRouter struct {
	toolexec.DaemonRouter
	t       *testing.T
	userID  string
	running bool
}

func (r *backgroundStopRouter) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID, command string, payload []byte, _ int32) ([]byte, error) {
	require.NoError(r.t, ctx.Err(), "the stop must survive cancellation")
	require.Equal(r.t, r.userID, userID)
	require.Equal(r.t, "owning-machine", daemonID)
	require.Equal(r.t, "exec.bg_kill", command)
	var req struct {
		ProcessID string `json:"process_id"`
	}
	require.NoError(r.t, json.Unmarshal(payload, &req))
	require.Equal(r.t, "adopted-process", req.ProcessID)
	r.running = false
	return []byte(`{}`), nil
}

func TestBackgroundAdoption_AStopCommittedAfterItsReadStopsTheProcess(t *testing.T) {
	t.Parallel()
	for _, alreadyEnded := range []bool{false, true} {
		t.Run(fmt.Sprint("alreadyEnded=", alreadyEnded), func(t *testing.T) {
			f := setupDurableStatusFixture(t)
			defer f.h.Cleanup()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			rows := rowreads.WithRepo(f.h.Repo())
			id := newToolCallID()
			now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
			require.NoError(t, db.UpsertToolCallStatus(ctx, rows, &core.ToolCall{
				ID: id, ChatID: f.chatID, ToolName: "shell", Status: core.ToolCallStatusExecuting,
				StartedAt: &now, RequestedAt: now, CreatedAt: now, UpdatedAt: now,
			}))
			stop := func() {
				require.NoError(t, db.UpsertToolCallStatus(context.Background(), rows, &core.ToolCall{
					ID: id, ChatID: f.chatID, ToolName: "shell", Status: core.ToolCallStatusCancelled,
					CompletedAt: &now, RequestedAt: now, CreatedAt: now, UpdatedAt: now,
				}))
				cancel()
			}
			repo := &endedMeanwhileStore{ExecuteToolsStore: rows, between: stop}
			if alreadyEnded {
				stop()
				repo.between = func() {}
			}
			router := &backgroundStopRouter{t: t, userID: "process-owner", running: true}
			a := &ExecuteToolsActivity{repo: repo, machines: router}
			tec := &toolExecutionContext{chatID: f.chatID, toolName: "shell", toolCallID: id, chat: &db.Chat{UserID: router.userID}}
			err := a.adoptBackgroundProcess(ctx, tec, &toolexec.ToolResult{
				Backgrounded: true, DaemonID: "owning-machine", Metadata: `{"process_id":"adopted-process"}`,
			}, now)
			require.ErrorContains(t, err, "background process stopped")
			assert.False(t, router.running)
			call, err := rows.GetToolCall(context.Background(), id)
			require.NoError(t, err)
			assert.Equal(t, core.ToolCallStatusCancelled, call.Status)
			require.NotNil(t, call.CompletedAt)
			assert.True(t, call.CompletedAt.Equal(now))
		})
	}
}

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
