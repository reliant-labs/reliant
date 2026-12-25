package store_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The first mark stands, whoever marks again, and no other thread is touched.
func TestMarkThreadExtendedCache_IsIdempotentAndChatScoped(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("cache-chat", at)))
	for _, id := range []string{"cache-thread", "cache-sibling"} {
		_, err := store.InsertThread(ctx, env.ORM, &core.Thread{ID: id, ChatID: "cache-chat"})
		require.NoError(t, err)
	}
	since := func(thread string) *time.Time {
		t.Helper()
		state, err := store.GetThreadCacheState(ctx, env.ORM, "cache-chat", thread, []string{"claude"}, at.Add(-time.Hour))
		require.NoError(t, err)
		return state.ExtendedSince
	}

	require.Nil(t, since("cache-thread"), "a new thread is on the 5-minute cache")
	require.NoError(t, store.MarkThreadExtendedCache(ctx, env.ORM, "other-chat", "cache-thread", at))
	require.Nil(t, since("cache-thread"), "scoped to the thread's chat")

	require.NoError(t, store.MarkThreadExtendedCache(ctx, env.ORM, "cache-chat", "cache-thread", at))
	require.NoError(t, store.MarkThreadExtendedCache(ctx, env.ORM, "cache-chat", "cache-thread", at.Add(time.Minute)))
	require.NotNil(t, since("cache-thread"))
	require.True(t, since("cache-thread").Equal(at), "the first mark stands")
	require.Nil(t, since("cache-sibling"))

	_, err := store.GetThreadCacheState(ctx, env.ORM, "cache-chat", "missing", []string{"claude"}, at)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// The previous request is the thread's newest successful chat request to one
// of the asked providers, and its time is its start, not its completion.
func TestGetThreadCacheState_PreviousStart(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	require.NoError(t, store.InsertChat(ctx, env.ORM, convChat("prev-chat", now)))
	for _, id := range []string{"prev-thread", "prev-idle"} {
		_, err := store.InsertThread(ctx, env.ORM, &core.Thread{ID: id, ChatID: "prev-chat"})
		require.NoError(t, err)
	}
	ledger := llmusagetest.New(t, env.Repo)
	record := func(id string, completed time.Duration, change func(*store.LLMCallUsageRecord)) {
		t.Helper()
		rec := store.LLMCallUsageRecord{
			ID: id, UserID: storetest.SeedUserID, ChatID: "prev-chat", ThreadID: "prev-thread", RunID: "run",
			Provider: "claude", Model: "m", AuthMode: store.LLMAuthModeSubscription, Purpose: store.LLMPurposeChat,
			Outcome: store.LLMOutcomeSuccess, LatencyMs: 90_000, Attempt: 1, CreatedAt: now.Add(-completed),
		}
		if change != nil {
			change(&rec)
		}
		_, err := ledger.RecordLLMCallUsage(ctx, rec)
		require.NoError(t, err)
	}
	record("older", 30*time.Minute, nil)
	record("previous", 10*time.Minute, nil)
	// Newer, and none of them the thread's previous request.
	record("sibling", time.Minute, func(r *store.LLMCallUsageRecord) { r.ThreadID = "prev-other" })
	record("failed", time.Minute, func(r *store.LLMCallUsageRecord) {
		r.Outcome, r.ErrorClass = store.LLMOutcomeError, "network"
	})
	record("compaction", time.Minute, func(r *store.LLMCallUsageRecord) { r.Purpose = store.LLMPurposeCompaction })
	record("elsewhere", time.Minute, func(r *store.LLMCallUsageRecord) { r.Provider = "codex" })

	providers := []string{"claude", "anthropic"}
	state, err := store.GetThreadCacheState(ctx, env.ORM, "prev-chat", "prev-thread", providers, now.Add(-time.Hour))
	require.NoError(t, err)
	require.NotNil(t, state.PreviousStart)
	require.True(t, state.PreviousStart.Equal(now.Add(-10*time.Minute-90*time.Second)), "got %s", state.PreviousStart)

	state, err = store.GetThreadCacheState(ctx, env.ORM, "prev-chat", "prev-thread", providers, now.Add(-5*time.Minute))
	require.NoError(t, err)
	require.Nil(t, state.PreviousStart, "bounded by since")

	state, err = store.GetThreadCacheState(ctx, env.ORM, "prev-chat", "prev-idle", providers, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Nil(t, state.PreviousStart, "a thread with no request")
}
