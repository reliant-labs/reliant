// Copyright (c) 2026 Reliant Labs
package tools

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/memory"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// Use durable history, not a stub that already knows the trust classification.
func TestMemoryWritesAfterMCPRead(t *testing.T) {
	env := storetest.New(t)
	ctx := context.Background()
	now := time.Now().UTC()
	require.NoError(t, store.InsertChat(ctx, env.ORM, &core.Chat{ID: "chat-1", UserID: storetest.SeedUserID, ProjectID: storetest.SeedProjectID, Title: "Memory", CreatedAt: now, UpdatedAt: now}))
	_, err := rowreads.Of(env.Repo).CreateThread(ctx, &core.Thread{ID: "thread-1", ChatID: "chat-1"})
	require.NoError(t, err)
	history := store.NewToolCallExtStore(env.ORM)
	threadID := "thread-1"
	for _, name := range []string{"mcp__mail__read", "mcp__custom-server__fetch_issue"} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, store.UpsertToolCall(ctx, env.ORM, &core.ToolCall{ID: name, ChatID: "chat-1", ThreadID: &threadID, ToolName: name, Status: core.ToolCallStatusCompleted, RequestedAt: now, CompletedAt: &now, CreatedAt: now, UpdatedAt: now}))
			read, err := history.ThreadReadOutsideText(ctx, "chat-1", "thread-1", nil)
			require.NoError(t, err)
			require.True(t, read, "MCP must be recognized even without static tool names")
			for _, scope := range [][2]string{{"other-chat", "thread-1"}, {"chat-1", "other-thread"}} {
				read, err = history.ThreadReadOutsideText(ctx, scope[0], scope[1], outsideTextTools())
				require.NoError(t, err)
				require.False(t, read, "history must stay scoped to chat and thread")
			}
			svc := &memory.MockService{RememberFunc: func(_ context.Context, req memory.RememberRequest) (*memory.Memory, error) {
				require.True(t, req.Untrusted)
				return &memory.Memory{ID: "candidate", Status: memory.StatusCandidate, Untrusted: true}, nil
			}}
			resp := memoryToolCall(t, ctx, NewRememberTool(memoryChatRepo(), svc, history), map[string]any{"subject": "s", "fact": "outside fact", "kind": "fact", "scope": "project"})
			require.False(t, resp.IsError, resp.Content)
			require.Len(t, svc.RememberCalls(), 1)
			require.Contains(t, resp.Content, "Saved unconfirmed")
			resp = memoryToolCall(t, ctx, NewReviseMemoryTool(memoryChatRepo(), svc, history), map[string]any{"id": "trusted", "action": "supersede", "new_fact": "outside fact"})
			require.True(t, resp.IsError)
			require.Contains(t, resp.Content, "Call remember with supersedes")
			require.Empty(t, svc.ReviseCalls())
			_, err = env.ORM.Bun().NewRaw("DELETE FROM tool_calls WHERE id = ?", name).Exec(ctx)
			require.NoError(t, err)
		})
	}
}
