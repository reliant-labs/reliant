// Copyright (c) 2025 Reliant Labs
package chatactivity_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/approvalwrite"
	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// kinds is what the owner's stream holds, oldest first: "activity" and "inbox".
func (f *fixture) kinds(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, u := range ledger(t, f.repo, f.userID) {
		switch {
		case u.UpdateType == reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED:
			out = append(out, "activity")
		case u.UpdateType == reliantv1.UserUpdateType_USER_UPDATE_TYPE_REFETCH && u.EntityID == string(core.RefetchInbox):
			require.JSONEq(t, `{"type":"inbox"}`, string(u.Data))
			require.Equal(t, f.chatID, *u.ChatID)
			out = append(out, "inbox")
		}
	}
	return out
}

func (f *fixture) approve(t *testing.T, id string) {
	t.Helper()
	require.NoError(t, approvalwrite.NewFromRepo(f.repo, f.svc).CreateApproval(context.Background(), &core.Approval{
		ID: id, ChatID: f.chatID, ApprovalType: 1, EntityID: id, Title: "approve " + id,
		Status: int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), CreatedAt: time.Now(),
	}))
}

// The Inbox is announced when what the chat has there changes, and only then: a
// second approval of a chat that already waits counts, though it moves no
// activity, and an announcement that changes nothing there does not.
func TestInboxIsAnnouncedWhenTheChatsItemsChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()

	require.NoError(t, f.svc.EmitChatActivityIfChanged(ctx, f.chatID))
	require.Equal(t, []string{"activity"}, f.kinds(t), "a new chat has nothing in the Inbox")

	f.approve(t, "a-1")
	require.Equal(t, []string{"activity", "activity", "inbox"}, f.kinds(t))
	f.approve(t, "a-2")
	require.Equal(t, []string{"activity", "activity", "inbox", "activity", "inbox"}, f.kinds(t), "a second approval")
	require.Equal(t, 5, f.pub.count(), "both updates are published")

	require.NoError(t, f.svc.EmitChatActivityIfChanged(ctx, f.chatID))
	require.Len(t, f.kinds(t), 6, "nothing changed in the Inbox")

	require.NoError(t, approvalwrite.NewFromRepo(f.repo, f.svc).UpdateApprovalStatus(ctx, "a-1", int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), nil, nil, nil))
	require.Equal(t, []string{"activity", "inbox"}, f.kinds(t)[6:], "one of two decided")
}

// A chat from before notes: what it last announced is unknown, so its next
// announcement tells the clients to read, once.
func TestInboxIsAnnouncedOnceForAChatWithNoNote(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	require.NoError(t, store.ForgetChatInboxNote(ctx, f.repo.ORM(), f.chatID))

	require.NoError(t, f.svc.EmitChatActivityIfChanged(ctx, f.chatID))
	require.NoError(t, f.svc.EmitChatActivityIfChanged(ctx, f.chatID))
	require.Equal(t, []string{"activity", "inbox", "activity"}, f.kinds(t))
}

// brokenNotes fails RefreshChatInboxNote the way Postgres does: the statement's
// error, in a transaction it has aborted.
type brokenNotes struct {
	chatactivity.InboxNotes
	db orm.Context
}

func (n brokenNotes) RefreshChatInboxNote(ctx context.Context, _ string) (bool, error) {
	_, err := n.db.Exec(ctx, `SELECT 1 FROM no_such_table`)
	return false, err
}

// A note that cannot be used costs neither the activity event nor the Inbox's,
// and is dropped, so the next announcement does not trust it.
func TestInboxIsAnnouncedWhenTheNoteIsUnusable(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	conn := f.repo.ORM()
	broken := chatactivity.New(chatactivity.Deps{
		Chats:     store.NewChatsWithActivityExtStore(conn),
		Updates:   store.NewUserUpdateExtStore(conn),
		Notes:     brokenNotes{InboxNotes: store.NewChatInboxNoteExtStore(conn), db: conn},
		Tx:        f.repo,
		Publisher: f.pub,
	})

	require.NoError(t, broken.EmitChatActivityIfChanged(ctx, f.chatID))
	require.Equal(t, []string{"activity", "inbox"}, f.kinds(t))
	require.Equal(t, 2, f.pub.count(), "the failed attempt published nothing")

	require.NoError(t, f.svc.EmitChatActivityIfChanged(ctx, f.chatID))
	require.Equal(t, []string{"activity", "inbox"}, f.kinds(t)[2:], "the dropped note is unknown again")
}

// A caller that rolls back announces neither, and leaves the note as it was.
func TestInboxIsNotAnnouncedForARolledBackChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	rolledBack := errors.New("roll back")
	err := f.repo.RunTx(context.Background(), orm.ReadCommitted, func(txCtx context.Context) error {
		require.NoError(t, f.svc.EmitChatActivityIfChanged(txCtx, f.chatID))
		return rolledBack
	})
	require.ErrorIs(t, err, rolledBack)
	require.Empty(t, f.kinds(t))
}
