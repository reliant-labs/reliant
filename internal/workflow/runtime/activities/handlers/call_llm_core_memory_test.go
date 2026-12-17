package handlers

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	cfgpkg "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// Canaries for the core memory block (L1): one fact per scope the block can
// carry, and one in a namespace only a GTM run reads.
const (
	corePersonalCanary = "CORE_PERSONAL_PR4"
	coreProjectCanary  = "CORE_PROJECT_PR4"
	coreGTMCanary      = "CORE_GTM_PR4"
	coreHeadingPrefix  = "# What Reliant remembers"
)

// coreMemoryWorld is a chat on a project whose owner has a personal fact, a
// project fact and a GTM-namespace project fact, all learned before the
// chat's first context window opened.
type coreMemoryWorld struct {
	h       *IdempotencyTestHelper
	chat    *db.Chat
	project *db.Project
	driver  *ambientCaptureDriver
	// coreMemory builds the block: the real memory service by default.
	coreMemory CoreMemory
}

func newCoreMemoryWorld(t *testing.T, core CoreMemory) *coreMemoryWorld {
	t.Helper()
	h := NewIdempotencyTestHelper(t)
	t.Cleanup(h.Cleanup)
	ctx := context.Background()
	project := h.CreateTestProject(ctx, uuid.NewString(), uuid.NewString())
	for _, f := range []struct{ scope, ns, subject string }{
		{"user", "general", corePersonalCanary},
		{"project", "general", coreProjectCanary},
		{"project", "gtm", coreGTMCanary},
	} {
		projectID := any(project.ID)
		if f.scope == "user" {
			projectID = nil
		}
		_, err := h.sqlDB.ExecContext(ctx, `INSERT INTO memory_items (id, scope, namespace, owner_user_id, project_id, kind, subject, body,
			status, author_kind, content_hash, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, 'fact', $6, 'remembered', 'active', 'user', $7, now() - interval '1 hour', now() - interval '1 hour')`,
			uuid.NewString(), f.scope, f.ns, project.UserID, projectID, f.subject, memory.ContentHash(f.subject, "remembered"))
		require.NoError(t, err)
	}
	chat := h.CreateTestChat(ctx, uuid.NewString(), project.ID, project.UserID)
	h.CreateTestUserMessageWithText(ctx, chat.ID, chat.ID, approvedBriefCanary)
	if core == nil {
		svc, err := memory.New(memory.Deps{DB: h.Repo().ORM()})
		require.NoError(t, err)
		core = svc
	}
	return &coreMemoryWorld{h: h, chat: chat, project: project, driver: &ambientCaptureDriver{}, coreMemory: core}
}

func (w *coreMemoryWorld) handler(t *testing.T) *CallLLMActivity {
	t.Helper()
	cfg := &cfgpkg.Config{GlobalMemoryMD: ambientGlobalCanary}
	return NewCallLLMActivity(CallLLMDeps{Store: catalogpintest.Repo(t, w.h.Repo()), Mailbox: store.NewAgentMessageExtStore(w.h.Repo().ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(w.h.Repo()), Messages: store.NewMessageExtStore(w.h.Repo().ORM()), Senders: store.NewThreadExtStore(w.h.Repo().ORM())}), Spawns: store.NewToolCallExtStore(w.h.Repo().ORM()), ConfigProvider: ambientConfigProvider{cfg}, DriverResolver: func(context.Context, string, models.Preferences, ...llm.DriverOption) (llm.Driver, error) {
		return w.driver, nil
	}}).WithCoreMemory(w.coreMemory)
}

// run takes one turn on thread and returns the core block the provider
// received ("" for none).
func (w *coreMemoryWorld) run(t *testing.T, input ActivityInput) string {
	t.Helper()
	input.Node.GetCallLlm().ToolsConfig = emptyAmbientTools()
	before := len(w.driver.sent)
	var out CallLLMOutput
	require.NoError(t, w.h.ExecuteActivity(w.handler(t).Execute, input, &out))
	require.Len(t, w.driver.sent, before+1, "the turn reached the provider")
	req := w.driver.sent[before]
	require.Contains(t, req.text(t), approvedBriefCanary)
	return coreBlockOf(req.Messages)
}

func coreBlockOf(msgs []message.Message) string {
	for _, m := range msgs {
		if m.Role != message.System {
			continue
		}
		for _, p := range m.Parts {
			if text, ok := p.(message.TextContent); ok && strings.HasPrefix(text.Text, coreHeadingPrefix) {
				return text.Text
			}
		}
	}
	return ""
}

// The core block reaches the real provider request by default, after the
// rule files; the ambient-memory opt-out removes it, whether set on the
// call, inherited at runtime, or latched on an ancestor thread.
func TestCallLLM_CoreMemoryProviderBoundary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                       string
		local, inherited, ancestor bool
	}{
		{name: "default injects the core block"},
		{name: "call opts out", local: true},
		{name: "inherited exclusion", inherited: true},
		{name: "ancestor thread excluded", ancestor: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newCoreMemoryWorld(t, nil)
			ctx := context.Background()
			thread := w.chat.ID
			if tc.ancestor {
				_, err := w.h.sqlDB.ExecContext(ctx, "UPDATE threads SET exclude_ambient_memory = true WHERE id = $1", w.chat.ID)
				require.NoError(t, err)
				parent := w.chat.ID
				thread = uuid.NewString()
				_, err = w.h.Repo().CreateThread(ctx, &db.Thread{ID: thread, ChatID: w.chat.ID, ParentThreadID: &parent})
				require.NoError(t, err)
				_, err = w.h.Repo().CreateContextWindow(ctx, &db.ContextWindow{ID: w.chat.ID + ":" + thread + ":0", ThreadID: thread, Sequence: 0})
				require.NoError(t, err)
				w.h.CreateTestUserMessageWithText(ctx, w.chat.ID, thread, approvedBriefCanary)
			}
			input := callLLMInput(w.chat.ID, thread, "mock-model")
			input.Runtime.ExcludeAmbientMemory = tc.inherited
			input.Node.GetCallLlm().ExcludeAmbientMemory = tc.local
			block := w.run(t, input)
			text := w.driver.sent[0].text(t)
			if tc.local || tc.inherited || tc.ancestor {
				require.Empty(t, block)
				for _, canary := range []string{corePersonalCanary, coreProjectCanary, coreGTMCanary, ambientGlobalCanary} {
					require.NotContains(t, text, canary)
				}
				var uses int
				require.NoError(t, w.h.sqlDB.QueryRowContext(ctx, "SELECT count(*) FROM memory_uses WHERE chat_id = $1", w.chat.ID).Scan(&uses))
				require.Zero(t, uses, "an excluded turn records no memory use")
				return
			}
			require.Contains(t, block, "## General")
			require.Contains(t, block, corePersonalCanary)
			require.Contains(t, block, coreProjectCanary)
			require.NotContains(t, block, coreGTMCanary, "a run without a memory policy reads general only")
			require.Less(t, strings.Index(text, ambientGlobalCanary), strings.Index(text, coreProjectCanary), "the block follows the rule files")
		})
	}
}

// A personal fact never reaches a provider from a chat another person can
// see (here, a person granted on it); the project's facts still do.
func TestCallLLM_CoreMemoryPersonalFactsAbsentInSharedChat(t *testing.T) {
	t.Parallel()
	w := newCoreMemoryWorld(t, nil)
	_, err := w.h.sqlDB.ExecContext(context.Background(), "INSERT INTO chat_members (chat_id, user_id, role, granted_by) VALUES ($1, $2, 'view', $3)",
		w.chat.ID, uuid.NewString(), w.chat.UserID)
	require.NoError(t, err)
	block := w.run(t, callLLMInput(w.chat.ID, w.chat.ID, "mock-model"))
	require.Contains(t, block, coreProjectCanary)
	require.NotContains(t, w.driver.sent[0].text(t), corePersonalCanary)
}

// Two turns of one context window carry the same block, byte for byte, even
// when a fact is learned between them: the prompt cache holds.
func TestCallLLM_CoreMemoryStableAcrossTurns(t *testing.T) {
	t.Parallel()
	w := newCoreMemoryWorld(t, nil)
	first := w.run(t, callLLMInput(w.chat.ID, w.chat.ID, "mock-model"))
	require.Contains(t, first, coreProjectCanary)
	_, err := w.h.sqlDB.ExecContext(context.Background(), `INSERT INTO memory_items (id, scope, namespace, owner_user_id, project_id, kind, subject, body, status, author_kind, content_hash)
		VALUES ($1, 'project', 'general', $2, $3, 'fact', 'LEARNED_MID_WINDOW', 'later', 'active', 'user', $4)`,
		uuid.NewString(), w.project.UserID, w.project.ID, memory.ContentHash("LEARNED_MID_WINDOW", "later"))
	require.NoError(t, err)
	second := w.run(t, callLLMInput(w.chat.ID, w.chat.ID, "mock-model"))
	require.Equal(t, first, second)
}

// The run's memory policy reaches the block: a GTM run's block leads with
// its GTM section and still carries general facts.
func TestCallLLM_CoreMemoryFollowsRunNamespace(t *testing.T) {
	t.Parallel()
	w := newCoreMemoryWorld(t, nil)
	input := callLLMInput(w.chat.ID, w.chat.ID, "mock-model")
	input.Runtime.MemoryPolicy = &types.RunMemoryPolicy{Read: []string{"gtm", "general"}, Write: "gtm", From: "preset"}
	block := w.run(t, input)
	require.Contains(t, block, coreGTMCanary)
	require.Contains(t, block, coreProjectCanary)
	require.Less(t, strings.Index(block, "## GTM memory"), strings.Index(block, "## General"))
}

type failingCoreMemory struct{}

func (failingCoreMemory) CoreBlock(context.Context, memory.CoreRequest) (*memory.CoreBlock, error) {
	return nil, errors.New("memory store unavailable")
}

// Memory is an aid: when it fails, the turn goes out without the block.
func TestCallLLM_CoreMemoryFailureStillSends(t *testing.T) {
	t.Parallel()
	w := newCoreMemoryWorld(t, failingCoreMemory{})
	block := w.run(t, callLLMInput(w.chat.ID, w.chat.ID, "mock-model"))
	require.Empty(t, block)
	require.Contains(t, w.driver.sent[0].text(t), ambientGlobalCanary, "the rule files still go out")
}
