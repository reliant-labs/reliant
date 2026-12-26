// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// failingLinkStore fails the first links of a summary to its window.
type failingLinkStore struct {
	CompactStore
	failures int
}

func (s *failingLinkStore) SetCompactionSummaryMessage(ctx context.Context, cwID, messageID string) (*db.ContextWindow, error) {
	if s.failures > 0 {
		s.failures--
		return nil, errors.New("connection reset")
	}
	return s.CompactStore.SetCompactionSummaryMessage(ctx, cwID, messageID)
}

func compactOver(t *testing.T, h *IdempotencyTestHelper, linkFailures int) *CompactActivity {
	t.Helper()
	return NewCompactActivity(CompactDeps{
		ToolResults:    toolCallsOf(h.Repo()),
		Store:          &failingLinkStore{CompactStore: catalogpintest.Repo(t, h.Repo()), failures: linkFailures},
		Threads:        threads.New(threads.Deps{Repo: rowreads.WithRepo(h.Repo()), Chats: nil, Messages: store.NewMessageExtStore(h.Repo().ORM()), Senders: store.NewThreadExtStore(h.Repo().ORM()), Signaler: nil, ToolCanceler: nil}),
		DriverResolver: (&countingSummaryDriver{}).resolver(),
	})
}

// compactInRun compacts thread as the first activity of a run of its own, so
// every call reaches the same activity id.
func compactInRun(t *testing.T, compact *CompactActivity, runID, chatID, thread string) error {
	t.Helper()
	input := CompactInput{ChatID: chatID, Thread: thread}.V3()
	input.Node.GetCompact().Force = &reliantv1.CelBool{Value: &reliantv1.CelBool_Literal{Literal: true}}
	env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
	env.SetStartWorkflowOptions(client.StartWorkflowOptions{ID: runID})
	env.RegisterActivity(compact.Execute)
	env.ExecuteWorkflow(func(ctx workflow.Context) error {
		ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
			StartToCloseTimeout: time.Minute,
			RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2},
		})
		return workflow.ExecuteActivity(ctx, compact.Execute, input).Get(ctx, nil)
	})
	require.True(t, env.IsWorkflowCompleted())
	return env.GetWorkflowError()
}

// requireOwnSummary checks that thread's latest window opens with a summary of
// its own and that the next turn has a history to send.
func requireOwnSummary(t *testing.T, h *IdempotencyTestHelper, chatID, thread string) *db.Message {
	t.Helper()
	ctx := context.Background()
	cw, err := store.GetLatestContextWindow(ctx, h.Repo().ORM(), thread)
	require.NoError(t, err)
	require.NotNil(t, cw.CompactionSummaryMessageID)
	summary, err := store.FindMessage(ctx, h.Repo().ORM(), *cw.CompactionSummaryMessageID)
	require.NoError(t, err)
	require.NotNil(t, summary)
	assert.Equal(t, cw.ID, summary.ContextWindowID, "the window's summary is in the window")
	history, err := LoadMessagesForLLM(ctx, rowreads.WithRepo(h.Repo()), toolCallsOf(h.Repo()), chatID, thread, nil)
	require.NoError(t, err)
	assert.Len(t, history, 1, "the turn after a compaction starts from its summary")
	return summary
}

// Two runs of one chat reach the same Temporal activity id. The second run's
// compaction used to find the first one's summary, save nothing, and leave its
// thread on an empty window ("cannot call LLM with empty message history").
func TestCompact_SameActivityIDInAnotherRunSavesItsOwnSummary(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	chatID, first, _ := setupChatWithWorkflowAndThread(t, h.Repo())
	second := "second-" + chatID
	h.CreateTestThreadAndContextWindow(context.Background(), chatID, second)
	compact := compactOver(t, h, 0)

	var saved []string
	for _, thread := range []string{first, second} {
		h.CreateTestUserMessageWithText(context.Background(), chatID, thread, strings.Repeat("work ", 400))
		require.NoError(t, compactInRun(t, compact, "run-of-"+thread, chatID, thread))
		saved = append(saved, requireOwnSummary(t, h, chatID, thread).ID)
	}
	assert.NotEqual(t, saved[0], saved[1])
}

// A retry of one compaction still finds the summary its first attempt saved,
// so the thread keeps one.
func TestCompact_RetryReplacesItsOwnSummary(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	chatID, thread, _ := setupChatWithWorkflowAndThread(t, h.Repo())
	h.CreateTestUserMessageWithText(context.Background(), chatID, thread, strings.Repeat("work ", 400))

	require.NoError(t, compactInRun(t, compactOver(t, h, 1), "run", chatID, thread))
	requireOwnSummary(t, h, chatID, thread)
	assert.Equal(t, 2, h.CountMessages(context.Background(), chatID), "the user's message and one summary")
}

// A key that another thread's message holds saves nothing and opens no window.
func TestCompact_AnotherThreadsMessageIsNeverItsSummary(t *testing.T) {
	testkit.Slow(t, "runs workflow activities against pgtest's Postgres")
	t.Parallel()

	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	chatID, first, _ := setupChatWithWorkflowAndThread(t, h.Repo())
	second := "second-" + chatID
	h.CreateTestThreadAndContextWindow(ctx, chatID, second)
	compact := compactOver(t, h, 0)
	h.CreateTestUserMessageWithText(ctx, chatID, first, strings.Repeat("work ", 400))
	h.CreateTestUserMessageWithText(ctx, chatID, second, strings.Repeat("work ", 400))

	require.NoError(t, compactInRun(t, compact, "run", chatID, first))
	require.ErrorContains(t, compactInRun(t, compact, "run", chatID, second), "already saved message")

	requireOwnSummary(t, h, chatID, first)
	seq, err := store.GetMaxSequenceForThread(ctx, h.Repo().ORM(), second)
	require.NoError(t, err)
	assert.Zero(t, seq, "no new context window may be opened")
}
