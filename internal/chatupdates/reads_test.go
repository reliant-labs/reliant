// Copyright (c) 2025 Reliant Labs
package chatupdates_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// A message update written without its content blocks reads back completed
// with them (the MessageWithBlocks shape, seq included); any other update
// reads back as written. The store roles read the same through rowreads.
func TestGetUpdatesSince_CompletesAMinimalMessageUpdate(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	_, err := store.InsertThread(ctx, f.repo.ORM(), &core.Thread{ID: f.chatID, ChatID: f.chatID, CreatedAt: time.Now()})
	require.NoError(t, err)
	msg, err := messagewrite.Over(f.repo).SaveMessageToThread(ctx, f.chatID, f.chatID, 1, "hello", nil, nil, nil)
	require.NoError(t, err)
	before, err := f.svc.GetLatestUpdateSequence(ctx, f.chatID)
	require.NoError(t, err)

	minimal, err := json.Marshal(map[string]any{"id": msg.ID})
	require.NoError(t, err)
	require.NoError(t, f.repo.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		_, err := store.AppendChatUpdate(ctx, f.repo.ORM(), f.chatID, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_MESSAGE, msg.ID, string(minimal))
		return err
	}))
	require.NoError(t, f.svc.EmitChatRefetch(ctx, f.chatID, core.RefetchPlanTasks))

	got, err := f.svc.GetUpdatesSince(ctx, f.chatID, before, 0)
	require.NoError(t, err)
	require.Len(t, got, 2)

	var payload map[string]any
	require.NoError(t, json.Unmarshal(got[0].Data, &payload))
	assert.Equal(t, msg.ID, payload["id"])
	assert.EqualValues(t, msg.Seq, payload["seq"])
	blocks, ok := payload["content_blocks"].([]any)
	require.True(t, ok, "the message update was not completed with its blocks: %s", got[0].Data)
	require.Len(t, blocks, 1)
	assert.Equal(t, "hello", blocks[0].(map[string]any)["content"])

	var refetch core.RefetchData
	require.NoError(t, json.Unmarshal(got[1].Data, &refetch))
	assert.Equal(t, core.RefetchPlanTasks, refetch.Type)

	latest, err := f.svc.GetLatestUpdateSequence(ctx, f.chatID)
	require.NoError(t, err)
	assert.Equal(t, got[1].SequenceNumber, latest)

	viaRows, err := rowreads.WithRepo(f.repo).GetUpdatesSince(ctx, f.chatID, before, 0)
	require.NoError(t, err)
	require.Len(t, viaRows, 2)
	assert.JSONEq(t, string(got[0].Data), string(viaRows[0].Data))
}

// A user's stream reads back in sequence order after the cursor, and an
// unnamed limit reads a page rather than nothing.
func TestGetUserUpdatesSince_ReadsAfterTheCursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	for _, kind := range []core.RefetchType{core.RefetchConfigHealth, core.RefetchInbox, core.RefetchPlanTasks} {
		require.NoError(t, f.svc.EmitUserRefetch(ctx, f.userID, kind, core.RefetchOpts{}))
	}
	latest, err := f.svc.GetLatestUserUpdateSequence(ctx, f.userID)
	require.NoError(t, err)

	got, err := f.svc.GetUserUpdatesSince(ctx, f.userID, latest-2, 0)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, latest-1, got[0].SequenceNumber)
	assert.Equal(t, latest, got[1].SequenceNumber)

	viaRows, err := rowreads.WithRepo(f.repo).GetLatestUserUpdateSequence(ctx, f.userID)
	require.NoError(t, err)
	assert.Equal(t, latest, viaRows)
}
