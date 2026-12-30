// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/stretchr/testify/require"
)

// toolCallStatusRepo is repo as UpsertToolCallStatus's store, the way
// rowreads.Repo serves it outside this package (which cannot import
// rowreads): the message and tool-call rows, read and written through the
// store over TestDB's handle.
type toolCallStatusRepo struct{ *TestDB }

func (r toolCallStatusRepo) GetToolCall(ctx context.Context, id string) (*core.ToolCall, error) {
	call, err := store.FindToolCall(ctx, r.ORM(), id)
	if err == nil && call == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("tool call"), id)
	}
	return call, err
}

func (r toolCallStatusRepo) CreateToolCallStatus(ctx context.Context, call *core.ToolCall) error {
	return store.CreateToolCallStatus(ctx, r.ORM(), call)
}

func (r toolCallStatusRepo) UpdateToolCallStatus(ctx context.Context, call *core.ToolCall) error {
	return store.UpdateToolCallStatus(ctx, r.ORM(), call)
}

func (r toolCallStatusRepo) GetContentBlockByToolCallID(ctx context.Context, toolCallID string) (*MessageContentBlock, error) {
	block, err := store.FindToolBlock(ctx, r.ORM(), toolCallID, reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL)
	if err == nil && block == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("tool call"), toolCallID)
	}
	return block, err
}

func (r toolCallStatusRepo) GetMessage(ctx context.Context, id string) (*Message, error) {
	msg, err := store.FindMessage(ctx, r.ORM(), id)
	if err == nil && msg == nil {
		return nil, fmt.Errorf("%w: %s", svcerr.NotFound("message"), id)
	}
	return msg, err
}

// The three writers of tool status each know only part of a call. This is the
// property that lets them interleave: a later writer that omits a field must
// not blank what an earlier one recorded.
func TestUpsertToolCallStatusPreservesFieldsAcrossWriters(t *testing.T) {
	t.Parallel()

	repo, _, cleanup := setupTestRepo(t)
	defer cleanup()
	ctx := context.Background()

	f := setupToolCallFixture(t, repo)
	callID := "toolu_" + uuid.New().String()
	startedAt := time.Now().UTC()

	// Writer 1 (the execute_tools activity) knows the input, thread, message
	// and start time.
	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ThreadID:    &f.threadID,
		MessageID:   &f.messageID,
		ToolName:    "bash",
		Input:       []byte(`{"command":"sleep 60"}`),
		Status:      core.ToolCallStatusExecuting,
		StartedAt:   &startedAt,
		RequestedAt: startedAt,
		CreatedAt:   startedAt,
		UpdatedAt:   startedAt,
	}))

	// Writer 2 (the CancelToolCall handler) knows only that it was cancelled.
	completedAt := time.Now().UTC()
	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "bash",
		Status:      core.ToolCallStatusCancelled,
		CompletedAt: &completedAt,
		RequestedAt: completedAt,
		CreatedAt:   completedAt,
		UpdatedAt:   completedAt,
	}))

	got, err := store.FindToolCall(ctx, repo.ORM(), callID)
	require.NoError(t, err)

	// The second writer's status wins.
	require.Equal(t, core.ToolCallStatusCancelled, got.Status)
	require.NotNil(t, got.CompletedAt)

	// Everything it did not know is still there.
	require.NotNil(t, got.StartedAt, "started_at must survive a writer that doesn't know it")
	require.Equal(t, f.threadID, *got.ThreadID)
	require.Equal(t, f.messageID, *got.MessageID)
	require.JSONEq(t, `{"command":"sleep 60"}`, string(got.Input))
	require.Equal(t, startedAt.Unix(), got.RequestedAt.Unix(),
		"requested_at is set by the first write and never moves")
}

// A caller that does supply a field overrides the persisted one -- inheritance
// fills gaps, it does not freeze values.
func TestUpsertToolCallStatusCallerValuesWin(t *testing.T) {
	t.Parallel()

	repo, _, cleanup := setupTestRepo(t)
	defer cleanup()
	ctx := context.Background()

	f := setupToolCallFixture(t, repo)
	callID := "toolu_" + uuid.New().String()
	now := time.Now().UTC()

	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "bash",
		Input:       []byte(`{"command":"first"}`),
		Status:      core.ToolCallStatusPending,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	errMsg := "boom"
	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:           callID,
		ChatID:       f.chatID,
		ToolName:     "bash",
		Input:        []byte(`{"command":"second"}`),
		Status:       core.ToolCallStatusFailed,
		ErrorMessage: &errMsg,
		RequestedAt:  now,
		CreatedAt:    now,
		UpdatedAt:    now,
	}))

	got, err := store.FindToolCall(ctx, repo.ORM(), callID)
	require.NoError(t, err)
	require.JSONEq(t, `{"command":"second"}`, string(got.Input))
	require.Equal(t, core.ToolCallStatusFailed, got.Status)
	require.Equal(t, "boom", *got.ErrorMessage)
}

// The first write for a call has no existing row to read. That is the normal
// case, not an error.
// A call that reached a terminal status has its outcome. A later writer that
// still thinks it is running must not resurrect it: that is what leaves the UI
// spinning on a call that already finished.
func TestUpsertToolCallStatusTerminalIsOneWay(t *testing.T) {
	t.Parallel()

	repo, _, cleanup := setupTestRepo(t)
	defer cleanup()
	ctx := context.Background()

	f := setupToolCallFixture(t, repo)
	callID := "toolu_" + uuid.New().String()
	now := time.Now().UTC()

	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "spawn",
		Status:      core.ToolCallStatusCompleted,
		CompletedAt: &now,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	// A racing writer that still believes the call is executing.
	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "spawn",
		Status:      core.ToolCallStatusExecuting,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	got, err := store.FindToolCall(ctx, repo.ORM(), callID)
	require.NoError(t, err)
	require.Equal(t, core.ToolCallStatusCompleted, got.Status,
		"a non-terminal write must not move a terminal call back to running")
	require.NotNil(t, got.CompletedAt)

	// Nor may a later TERMINAL write rewrite it: the first terminal write is
	// the call's outcome (store.UpdateToolCallStatus). A cancel landing after a
	// failure describes a call that was already over.
	failedCallID := "toolu_" + uuid.New().String()
	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          failedCallID,
		ChatID:      f.chatID,
		ToolName:    "spawn",
		Status:      core.ToolCallStatusFailed,
		CompletedAt: &now,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          failedCallID,
		ChatID:      f.chatID,
		ToolName:    "spawn",
		Status:      core.ToolCallStatusCancelled,
		CompletedAt: &now,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	got, err = store.FindToolCall(ctx, repo.ORM(), failedCallID)
	require.NoError(t, err)
	require.Equal(t, core.ToolCallStatusFailed, got.Status,
		"the first terminal write wins")
}

// Cleanup's orphan sweep re-closing a row that was already closed moved its
// completed_at (3 rows in 15 days of dev-stack data), and an abandoned
// activity attempt can now finish after its re-dispatch reported the call
// interrupted. Neither may rewrite the outcome the first terminal write
// recorded -- but either may still fill in a column that write did not know.
func TestUpsertToolCallStatusFirstTerminalWriteWins(t *testing.T) {
	t.Parallel()

	repo, _, cleanup := setupTestRepo(t)
	defer cleanup()
	ctx := context.Background()

	f := setupToolCallFixture(t, repo)
	callID := "toolu_" + uuid.New().String()
	closedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	interrupted := "interrupted"

	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:           callID,
		ChatID:       f.chatID,
		ToolName:     "bash",
		Status:       core.ToolCallStatusFailed,
		ErrorMessage: &interrupted,
		CompletedAt:  &closedAt,
		RequestedAt:  closedAt,
		CreatedAt:    closedAt,
		UpdatedAt:    closedAt,
	}))

	for _, late := range []core.ToolCallStatus{
		core.ToolCallStatusCompleted, // the abandoned attempt finishing late
		core.ToolCallStatusCancelled, // Cleanup re-closing an orphan
	} {
		lateAt := time.Now().UTC()
		lateErr := "late writer"
		require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
			ID:           callID,
			ChatID:       f.chatID,
			MessageID:    &f.messageID,
			ToolName:     "bash",
			Status:       late,
			ErrorMessage: &lateErr,
			CompletedAt:  &lateAt,
			RequestedAt:  lateAt,
			CreatedAt:    lateAt,
			UpdatedAt:    lateAt,
		}))

		got, err := store.FindToolCall(ctx, repo.ORM(), callID)
		require.NoError(t, err)
		require.Equal(t, core.ToolCallStatusFailed, got.Status, "late %v must not replace the first outcome", late)
		require.NotNil(t, got.CompletedAt)
		require.True(t, got.CompletedAt.Equal(closedAt),
			"late %v moved completed_at from %s to %s", late, closedAt, got.CompletedAt)
		require.Equal(t, interrupted, *got.ErrorMessage)
		require.NotNil(t, got.MessageID, "a late write may still fill in what the first one did not know")
		require.Equal(t, f.messageID, *got.MessageID)
	}
}

// Cancelling one tool must not erase a sibling that already finished.
//
// All of a turn's tool calls execute as parallel goroutines under one shared
// context, so a cancellation aimed at one of them used to arrive for all of
// them -- and because CANCELLED is itself terminal, the one-way-door guard
// above let it overwrite a COMPLETED row. The tool's real output was then gone
// from the durable record, and a reload showed a finished tool as cancelled.
func TestUpsertToolCallStatusCompletedIsNotDowngradedToCancelled(t *testing.T) {
	testkit.Slow(t, "a DB-backed test with many round trips to pgtest's Postgres")
	t.Parallel()

	repo, _, cleanup := setupTestRepo(t)
	defer cleanup()
	ctx := context.Background()

	f := setupToolCallFixture(t, repo)
	callID := "toolu_" + uuid.New().String()
	now := time.Now().UTC()

	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "bash",
		Status:      core.ToolCallStatusCompleted,
		CompletedAt: &now,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	// A cancel aimed at a sibling tool, arriving after this one completed.
	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "bash",
		Status:      core.ToolCallStatusCancelled,
		CompletedAt: &now,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	got, err := store.FindToolCall(ctx, repo.ORM(), callID)
	require.NoError(t, err)
	require.Equal(t, core.ToolCallStatusCompleted, got.Status,
		"a completed tool call must not be relabelled cancelled")
}

func TestUpsertToolCallStatusFirstWriteHasNoExistingRow(t *testing.T) {
	t.Parallel()

	repo, _, cleanup := setupTestRepo(t)
	defer cleanup()
	ctx := context.Background()

	f := setupToolCallFixture(t, repo)
	callID := "toolu_" + uuid.New().String()
	now := time.Now().UTC()

	require.NoError(t, UpsertToolCallStatus(ctx, toolCallStatusRepo{repo}, &core.ToolCall{
		ID:          callID,
		ChatID:      f.chatID,
		ToolName:    "grep",
		Status:      core.ToolCallStatusPending,
		RequestedAt: now,
		CreatedAt:   now,
		UpdatedAt:   now,
	}))

	got, err := store.FindToolCall(ctx, repo.ORM(), callID)
	require.NoError(t, err)
	require.Equal(t, core.ToolCallStatusPending, got.Status)
	require.Equal(t, "grep", got.ToolName)
}
