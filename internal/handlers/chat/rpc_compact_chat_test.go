// Copyright (c) 2026 Reliant Labs
package chat

import (
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// A thread no turn is recorded for is refused with what to do about it; once
// one is, the compaction starts with what says who serves the chat now.
func TestCompactChat_NeedsARecordedTurn(t *testing.T) {
	t.Parallel()
	ctx, fx, repo, temporal, svc := selectionFixture(t, db.Completed())
	temporal.exists = false
	svc.deps.LastRequests = store.NewThreadRequestSnapshotExtStore(repo.ORM())
	_, err := messagewrite.Over(repo).SaveMessageToThread(ctx, fx.chatID, fx.rootThreadID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "hello", nil, nil, nil)
	require.NoError(t, err)
	db.SeedProviderAccount(t, repo, "test-user", "codex", "test-codex")
	setSelection(t, ctx, repo, fx.chatID, map[string]any{"model": map[string]any{"id": switchedModel}})
	chat, err := store.GetChat(ctx, repo.ORM(), fx.chatID)
	require.NoError(t, err)
	_, err = svc.storeChatProvider(ctx, "test-user", chat, "builtin://agent", "codex")
	require.NoError(t, err)
	req := connect.NewRequest(&reliantv1.CompactChatRequest{ChatId: fx.chatID, ThreadId: fx.rootThreadID})

	_, err = svc.CompactChat(ctx, req)
	require.True(t, svcerr.IsFailedPrecondition(err), "%v", err)
	require.ErrorContains(t, err, "Send a message first")

	require.NoError(t, store.PutThreadRequestSnapshot(ctx, repo.ORM(), fx.rootThreadID, "{}", time.Now()))
	_, err = svc.CompactChat(ctx, req)
	require.NoError(t, err)
	in := temporal.lastStart(t)
	assert.Equal(t, fx.rootThreadID, in.Inputs["thread"])
	assert.Equal(t, switchedModel, modelID(t, in.Inputs["model"]))
	assert.Equal(t, "codex", in.Inputs[v2.InputKeyProviderSwitch])
}
