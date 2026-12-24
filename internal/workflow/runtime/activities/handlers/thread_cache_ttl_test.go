// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"

	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/cache"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/llmusage/llmusagetest"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

// cacheThread is a chat whose root thread's prompt cache is under test.
type cacheThread struct {
	t    *testing.T
	h    *IdempotencyTestHelper
	chat *db.Chat
	n    int
}

func newCacheThread(t *testing.T, id string) *cacheThread {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	project := h.CreateTestProject(ctx, "proj-"+id, "user-"+id)
	chat := h.CreateTestChat(ctx, "chat-"+id, project.ID, project.UserID)
	h.CreateTestUserMessage(ctx, chat.ID, chat.ID)
	return &cacheThread{t: t, h: h, chat: chat}
}

// requested records a successful chat request that started at start and took
// latency.
func (c *cacheThread) requested(start time.Time, latency time.Duration, provider, model string) {
	c.t.Helper()
	c.n++
	_, err := llmusagetest.New(c.t, c.h.Repo()).RecordLLMCallUsage(context.Background(), store.LLMCallUsageRecord{
		ID: c.chat.ID + "/" + string(rune('a'+c.n)), UserID: c.chat.UserID, ChatID: c.chat.ID, ThreadID: c.chat.ID, RunID: "run",
		Provider: provider, Model: model, AuthMode: store.LLMAuthModeBYOK, Purpose: store.LLMPurposeChat,
		Outcome: store.LLMOutcomeSuccess, LatencyMs: latency.Milliseconds(), Attempt: 1, CreatedAt: start.Add(latency),
	})
	require.NoError(c.t, err)
}

func (c *cacheThread) threads() *threads.Service {
	repo := c.h.Repo()
	return threads.New(threads.Deps{
		Repo: rowreads.WithRepo(repo), Chats: chataccess.NewFromORM(repo.ORM()),
		Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
		Signaler: nil, ToolCanceler: nil, // nothing here interrupts a thread
	})
}

// ttl is what a new worker's activity decides for a request at now.
func (c *cacheThread) ttl(provider string, now time.Time) string {
	a := &CallLLMActivity{threadCache: store.NewThreadExtStore(c.h.Repo().ORM())}
	return a.threadCacheTTL(context.Background(), c.chat.ID, c.chat.ID, provider, now)
}

var cacheTestNow = time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)

func TestThreadCacheTTL_ByGapFromThePreviousStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		gap  time.Duration
		want string
	}{
		{"4m59s", 4*time.Minute + 59*time.Second, cache.TTL5m},
		{"5m01s", 5*time.Minute + time.Second, cache.TTL1h},
		{"60m", 60 * time.Minute, cache.TTL1h},
		{"61m", 61 * time.Minute, cache.TTL5m},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newCacheThread(t, "gap-"+tc.name)
			// It ran for 4 minutes: measured from its end, 5m01s would be
			// inside the 5-minute cache and 61m inside the hour.
			c.requested(cacheTestNow.Add(-tc.gap), 4*time.Minute, "claude", "claude-5.5-opus")
			require.Equal(t, tc.want, c.ttl("claude", cacheTestNow))
			// What was stored is what was decided.
			require.Equal(t, tc.want, c.ttl("claude", cacheTestNow.Add(24*time.Hour)))
		})
	}
}

func TestThreadCacheTTL_StaysOnceMoved(t *testing.T) {
	t.Parallel()
	c := newCacheThread(t, "sticky")
	require.Equal(t, cache.TTL5m, c.ttl("claude", cacheTestNow), "a thread's first request")

	c.requested(cacheTestNow, time.Second, "claude", "claude-5.5-opus")
	at := cacheTestNow.Add(20 * time.Minute)
	require.Equal(t, cache.TTL1h, c.ttl("claude", at))

	// Every ttl call is a new activity, so each of these is a restart too.
	c.requested(at, time.Second, "claude", "claude-5.5-opus")
	require.Equal(t, cache.TTL1h, c.ttl("claude", at.Add(time.Minute)), "a short gap")
	c.requested(at.Add(time.Minute), time.Second, "anthropic", "claude-5.6-sonnet")
	require.Equal(t, cache.TTL5m, c.ttl("anthropic", at.Add(2*time.Minute)), "API-key calls stay priced at 5m even on an upgraded thread")
	require.Equal(t, cache.TTL1h, c.ttl("claude", at.Add(5*time.Hour)), "a gap over an hour does not move it back")

	ctx := context.Background()
	var summary string
	require.NoError(t, c.h.DB().QueryRow(`SELECT id FROM messages WHERE chat_id = $1 LIMIT 1`, c.chat.ID).Scan(&summary))
	_, err := c.threads().Compact(ctx, c.chat.ID, summary)
	require.NoError(t, err)
	require.Equal(t, cache.TTL1h, c.ttl("claude", at.Add(6*time.Hour)), "compaction")
}

func TestThreadCacheTTL_APIKeyWritesStayOn5m(t *testing.T) {
	t.Parallel()
	c := newCacheThread(t, "api-key")
	c.requested(cacheTestNow.Add(-20*time.Minute), time.Second, "anthropic", "claude-5.6-sonnet")
	require.Equal(t, cache.TTL5m, c.ttl("anthropic", cacheTestNow), "a resumed API-key workload must not incur extended-write pricing")
	require.Equal(t, cache.TTL5m, c.ttl("claude", cacheTestNow), "an API-key request cannot establish subscription cache history")
}

func TestThreadCacheTTL_OtherProvidersAreNotDecided(t *testing.T) {
	t.Parallel()
	c := newCacheThread(t, "providers")
	c.requested(cacheTestNow.Add(-20*time.Minute), time.Second, "claude", "claude-5.5-opus")
	for _, provider := range []string{"copilot", "vertexai", "openrouter", "reliant", "codex", ""} {
		require.Empty(t, c.ttl(provider, cacheTestNow), provider)
	}
	require.Equal(t, cache.TTL1h, c.ttl("claude", cacheTestNow), "asking for another provider moved nothing")
}

// fakeThreadCache fails its reads or its writes.
type fakeThreadCache struct {
	state             store.ThreadCacheState
	readErr, writeErr error
	bounded           bool
	marks             int
}

func (f *fakeThreadCache) GetThreadCacheState(ctx context.Context, _, _ string, _ []string, _ time.Time) (store.ThreadCacheState, error) {
	_, f.bounded = ctx.Deadline()
	return f.state, f.readErr
}

func (f *fakeThreadCache) MarkThreadExtendedCache(context.Context, string, string, time.Time) error {
	f.marks++
	return f.writeErr
}

func TestThreadCacheTTL_StateFailures(t *testing.T) {
	t.Parallel()
	previous := cacheTestNow.Add(-20 * time.Minute)
	decide := func(f *fakeThreadCache) string {
		return (&CallLLMActivity{threadCache: f}).threadCacheTTL(context.Background(), "c", "t", "claude", cacheTestNow)
	}

	unread := &fakeThreadCache{readErr: errors.New("db down"), state: store.ThreadCacheState{PreviousStart: &previous}}
	require.Equal(t, cache.TTL5m, decide(unread))
	require.True(t, unread.bounded, "the read cannot hold the turn")
	require.Zero(t, unread.marks)

	unwritten := &fakeThreadCache{writeErr: errors.New("db down"), state: store.ThreadCacheState{PreviousStart: &previous}}
	require.Equal(t, cache.TTL1h, decide(unwritten), "the gap is known, so this request uses it")
	require.Equal(t, 1, unwritten.marks)

	require.Equal(t, cache.TTL5m, (&CallLLMActivity{}).threadCacheTTL(context.Background(), "c", "t", "claude", cacheTestNow), "no store")
}

// Serial: the kill switch is the process's.
func TestThreadCacheTTL_KillSwitch(t *testing.T) {
	c := newCacheThread(t, "switch")
	c.requested(cacheTestNow.Add(-20*time.Minute), time.Second, "claude", "claude-5.5-opus")
	t.Run("off", func(t *testing.T) {
		cache.SetIdleUpgradeOffForTest(t)
		require.Equal(t, cache.TTL5m, c.ttl("claude", cacheTestNow))
	})
	require.Equal(t, cache.TTL1h, c.ttl("claude", cacheTestNow), "off moved nothing; on again moves it")
	cache.SetIdleUpgradeOffForTest(t)
	require.Equal(t, cache.TTL5m, c.ttl("claude", cacheTestNow), "off covers a thread already moved")
}

// runTurn runs one CallLLM activity over threadCache and returns the options
// its driver was built with.
func (c *cacheThread) runTurn(threadCache ThreadCacheStore) llm.DriverOptions {
	c.t.Helper()
	repo := c.h.Repo()
	driver := &ledgerUsageDriver{name: "claude"}
	var sent llm.DriverOptions
	callLLM := NewCallLLMActivity(CallLLMDeps{
		Store: catalogpintest.Repo(c.t, repo), Mailbox: store.NewAgentMessageExtStore(repo.ORM()),
		Threads:        c.threads(),
		Spawns:         store.NewToolCallExtStore(repo.ORM()),
		ConfigProvider: &staticConfigProvider{},
		ThreadCache:    threadCache,
		DriverResolver: func(_ context.Context, _ string, _ models.Preferences, opts ...llm.DriverOption) (llm.Driver, error) {
			sent = llm.DriverOptions{}
			for _, opt := range opts {
				opt(&sent)
			}
			return driver, nil
		},
	}).WithUsageRecorder(llmusagetest.New(c.t, repo))

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(callLLMWithRetries)
	env.RegisterActivityWithOptions(callLLM.Execute, activity.RegisterOptions{Name: "CallLLM"})
	env.ExecuteWorkflow(callLLMWithRetries, buildPlainCallLLMInput(c.chat.ID))
	require.True(c.t, env.IsWorkflowCompleted())
	require.NoError(c.t, env.GetWorkflowError())
	require.Equal(c.t, 1, driver.streams, "the turn ran, once")
	return sent
}

// The whole turn: the resumed request itself is sent on the 1-hour cache and
// its Usage line says so; a state read that fails costs only the cache.
// Serial: it reads the process's log.
func TestCallLLM_ThreadCacheReachesTheDriverAndTheUsageLog(t *testing.T) {
	var logs syncBuffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	// loggedTTL is the last Usage line's cacheTTL.
	loggedTTL := func() any {
		t.Helper()
		logs.mu.Lock()
		dec := json.NewDecoder(bytes.NewReader(bytes.Clone(logs.buf.Bytes())))
		logs.mu.Unlock()
		var ttl any
		for dec.More() {
			var line map[string]any
			require.NoError(t, dec.Decode(&line))
			if line["msg"] == "[CallLLM] Usage" {
				ttl = line["cacheTTL"]
			}
		}
		return ttl
	}

	c := newCacheThread(t, "turn")
	threadCache := store.NewThreadExtStore(c.h.Repo().ORM())
	require.False(t, c.runTurn(threadCache).ExtendedCache, "a thread's first request")
	require.Equal(t, cache.TTL5m, loggedTTL())

	// The test environment has no run-scope interceptor to name the thread.
	idle := func() {
		t.Helper()
		_, err := c.h.DB().Exec(`UPDATE llm_call_usage SET thread_id = $1, created_at = now() - interval '20 minutes'`, c.chat.ID)
		require.NoError(t, err)
	}
	idle()
	require.False(t, c.runTurn(&fakeThreadCache{readErr: errors.New("db down")}).ExtendedCache)
	require.Equal(t, cache.TTL5m, loggedTTL())

	idle()
	require.True(t, c.runTurn(threadCache).ExtendedCache, "the request that resumes the thread")
	require.Equal(t, cache.TTL1h, loggedTTL())
	require.True(t, c.runTurn(threadCache).ExtendedCache, "and the next one")
}
