// yours: scaffolded once, never touched again — forge will not overwrite this file
// Contract test rows; canonical pattern in `forge skill load testing/patterns`.
package chatwrite_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatwrite"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// fixture is the service over mocks whose transaction runs its body inline.
type fixture struct {
	svc       chatwrite.Service
	tx        *chatwrite.MockTx
	chats     *chatwrite.MockChats
	views     *chatwrite.MockViews
	worktrees *chatwrite.MockWorktrees
	orgs      *chatwrite.MockOrgs
	activity  *chatwrite.MockActivity
	updates   *chatwrite.MockUserUpdates
	refetch   *chatwrite.MockRefetch
	waits     *chatwrite.MockWaits
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{
		tx: &chatwrite.MockTx{RunTxFunc: func(ctx context.Context, _ orm.TxPolicy, fn func(context.Context) error) error {
			return fn(ctx)
		}},
		chats:     &chatwrite.MockChats{},
		views:     &chatwrite.MockViews{},
		worktrees: &chatwrite.MockWorktrees{},
		orgs:      &chatwrite.MockOrgs{},
		activity:  &chatwrite.MockActivity{EmitChatActivityIfChangedFunc: func(context.Context, string) error { return nil }},
		updates:   &chatwrite.MockUserUpdates{CreateUserUpdateFunc: func(context.Context, *core.UserUpdate) error { return nil }},
		refetch: &chatwrite.MockRefetch{
			EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil },
			EmitChatRefetchFunc: func(context.Context, string, core.RefetchType) error { return nil },
		},
		waits: &chatwrite.MockWaits{CancelChatWaitsFunc: func(context.Context, string, string, string) (int64, error) { return 0, nil }},
	}
	svc, err := chatwrite.New(chatwrite.Deps{
		Tx: f.tx, Chats: f.chats, Views: f.views, Worktrees: f.worktrees, Orgs: f.orgs,
		Activity: f.activity, UserUpdates: f.updates, Refetch: f.refetch, Waits: f.waits,
	})
	require.NoError(t, err)
	f.svc = svc
	return f
}

// Archiving the last live chat of a worktree archives the worktree row with
// it, names the worktree on the chat, and announces the change.
func TestUpdateChatStateArchivesTheLastChatsWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wt := "wt-1"
	f.views.GetChatFunc = func(context.Context, string) (*core.Chat, error) {
		return &core.Chat{ID: "c1", UserID: "u1", ProjectID: "p1", WorktreeID: &wt, State: core.ChatStateIdle}, nil
	}
	f.worktrees.GetWorktreeFunc = func(context.Context, string) (*core.Worktree, error) {
		return &core.Worktree{ID: wt, Name: "feature"}, nil
	}
	f.worktrees.ArchiveWorktreeFunc = func(context.Context, string) error { return nil }
	f.chats.UpdateChatStateFunc = func(context.Context, string, core.ChatState, *string, time.Time) error { return nil }
	f.chats.GetLiveChatIDForWorktreeFunc = func(context.Context, string) (string, error) { return "", nil }

	require.NoError(t, f.svc.UpdateChatState(context.Background(), "c1", core.ChatStateArchived, "done"))

	writes := f.chats.UpdateChatStateCalls()
	require.Len(t, writes, 1)
	require.NotNil(t, writes[0].ArchivedWorktreeName)
	require.Equal(t, "feature", *writes[0].ArchivedWorktreeName)
	require.Len(t, f.worktrees.ArchiveWorktreeCalls(), 1)
	require.Len(t, f.refetch.EmitUserRefetchCalls(), 1)
	updates := f.updates.CreateUserUpdateCalls()
	require.Len(t, updates, 1)
	require.Equal(t, reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_STATE_CHANGE, updates[0].Update.UpdateType)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 1)
}

// A worktree another live chat still uses stays as it is.
func TestUpdateChatStateKeepsASharedWorktree(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	wt := "wt-1"
	f.views.GetChatFunc = func(context.Context, string) (*core.Chat, error) {
		return &core.Chat{ID: "c1", UserID: "u1", WorktreeID: &wt}, nil
	}
	f.worktrees.GetWorktreeFunc = func(context.Context, string) (*core.Worktree, error) {
		return &core.Worktree{ID: wt, Name: "feature"}, nil
	}
	f.chats.UpdateChatStateFunc = func(context.Context, string, core.ChatState, *string, time.Time) error { return nil }
	f.chats.GetLiveChatIDForWorktreeFunc = func(context.Context, string) (string, error) { return "c2", nil }

	require.NoError(t, f.svc.UpdateChatState(context.Background(), "c1", core.ChatStateArchived, "done"))
	require.Empty(t, f.worktrees.ArchiveWorktreeCalls())
}

// Archiving a chat cancels its waits and tells the chat's open clients;
// reviving one cancels none.
func TestUpdateChatStateCancelsAnArchivedChatsWaits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.views.GetChatFunc = func(context.Context, string) (*core.Chat, error) { return &core.Chat{ID: "c1", UserID: "u1"}, nil }
	f.chats.UpdateChatStateFunc = func(context.Context, string, core.ChatState, *string, time.Time) error { return nil }

	require.NoError(t, f.svc.UpdateChatState(ctx, "c1", core.ChatStateIdle, "revived"))
	require.Empty(t, f.waits.CancelChatWaitsCalls())

	require.NoError(t, f.svc.UpdateChatState(ctx, "c1", core.ChatStateArchived, "done"))
	require.Len(t, f.waits.CancelChatWaitsCalls(), 1)
	require.Empty(t, f.refetch.EmitChatRefetchCalls(), "the chat had no waits: nothing to announce")

	f.waits.CancelChatWaitsFunc = func(context.Context, string, string, string) (int64, error) { return 2, nil }
	require.NoError(t, f.svc.UpdateChatState(ctx, "c1", core.ChatStateArchived, "done"))
	cancels := f.waits.CancelChatWaitsCalls()
	require.Len(t, cancels, 2)
	require.Equal(t, "c1", cancels[1].ChatID)
	require.Equal(t, core.WaitCancelledByChatArchived, cancels[1].By)
	refetches := f.refetch.EmitChatRefetchCalls()
	require.Len(t, refetches, 1)
	require.Equal(t, "c1", refetches[0].ChatID)
	require.Equal(t, core.RefetchWaits, refetches[0].RefetchType)
}

// A chat whose waits could not be cancelled is not archived: the error
// leaves the transaction, and nothing is announced.
func TestUpdateChatStateFailsWithItsWaits(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.views.GetChatFunc = func(context.Context, string) (*core.Chat, error) { return &core.Chat{ID: "c1", UserID: "u1"}, nil }
	f.chats.UpdateChatStateFunc = func(context.Context, string, core.ChatState, *string, time.Time) error { return nil }
	f.waits.CancelChatWaitsFunc = func(context.Context, string, string, string) (int64, error) { return 0, errors.New("boom") }

	require.Error(t, f.svc.UpdateChatState(context.Background(), "c1", core.ChatStateArchived, "done"))
	require.Empty(t, f.updates.CreateUserUpdateCalls())
	require.Empty(t, f.refetch.EmitChatRefetchCalls())
}

// A failed state write announces nothing.
func TestUpdateChatStateFailureAnnouncesNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.views.GetChatFunc = func(context.Context, string) (*core.Chat, error) { return &core.Chat{ID: "c1"}, nil }
	f.chats.UpdateChatStateFunc = func(context.Context, string, core.ChatState, *string, time.Time) error {
		return errors.New("boom")
	}

	require.Error(t, f.svc.UpdateChatState(context.Background(), "c1", core.ChatStateIdle, "x"))
	require.Empty(t, f.updates.CreateUserUpdateCalls())
	require.Empty(t, f.activity.EmitChatActivityIfChangedCalls())
}

// The flag writes announce the chat's activity only when the row changed.
func TestFlagWritesAnnounceOnlyAChange(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	changed := false
	f.chats.SetChatDaemonBlockedFunc = func(context.Context, string, bool) (bool, error) { return changed, nil }
	f.chats.SetChatQueuedForMachineFunc = func(context.Context, string, bool) (bool, error) { return changed, nil }
	f.chats.QueueChatForMachineFunc = func(context.Context, string, *core.QueuedMachine) (bool, error) { return changed, nil }
	f.chats.SetChatAdoptedFunc = func(context.Context, string, string, bool) (bool, error) { return changed, nil }

	require.NoError(t, f.svc.SetChatDaemonBlocked(ctx, "c1", true))
	got, err := f.svc.SetChatQueuedForMachine(ctx, "c1", true)
	require.NoError(t, err)
	require.False(t, got)
	got, err = f.svc.QueueChatForMachine(ctx, "c1", nil)
	require.NoError(t, err)
	require.False(t, got)
	got, err = f.svc.SetChatAdopted(ctx, "c1", "u1", true)
	require.NoError(t, err)
	require.False(t, got)
	require.Empty(t, f.activity.EmitChatActivityIfChangedCalls())

	changed = true
	require.NoError(t, f.svc.SetChatDaemonBlocked(ctx, "c1", true))
	got, err = f.svc.SetChatQueuedForMachine(ctx, "c1", true)
	require.NoError(t, err)
	require.True(t, got)
	got, err = f.svc.QueueChatForMachine(ctx, "c1", nil)
	require.NoError(t, err)
	require.True(t, got)
	got, err = f.svc.SetChatAdopted(ctx, "c1", "u1", true)
	require.NoError(t, err)
	require.True(t, got)
	require.Len(t, f.activity.EmitChatActivityIfChangedCalls(), 4)
}

// Only a pin this call wrote is announced, as a chat_config_changed update.
func TestPinChatDaemonIfUnsetAnnouncesOnlyItsOwnPin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.chats.PinChatDaemonIfUnsetFunc = func(context.Context, string, string) (string, *store.PinnedChat, error) {
		return "d-other", nil, nil
	}
	stored, err := f.svc.PinChatDaemonIfUnset(ctx, "c1", "d1")
	require.NoError(t, err)
	require.Equal(t, "d-other", stored)
	require.Empty(t, f.updates.CreateUserUpdateCalls())

	f.chats.PinChatDaemonIfUnsetFunc = func(context.Context, string, string) (string, *store.PinnedChat, error) {
		return "d1", &store.PinnedChat{UserID: "u1", ProjectID: "p1"}, nil
	}
	stored, err = f.svc.PinChatDaemonIfUnset(ctx, "c1", "d1")
	require.NoError(t, err)
	require.Equal(t, "d1", stored)
	updates := f.updates.CreateUserUpdateCalls()
	require.Len(t, updates, 1)
	require.Equal(t, reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_CONFIG_CHANGED, updates[0].Update.UpdateType)
	require.Equal(t, "u1", updates[0].Update.UserID)
}

// A move takes the owner's org lock before it moves the chat, and moves
// nothing when the lock fails.
func TestMoveChatToProjectLocksTheOwnersOrgsFirst(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.orgs.LockUserOrgsFunc = func(context.Context, string, ...store.OrgRead) error { return errors.New("locked out") }
	_, err := f.svc.MoveChatToProject(ctx, store.ChatMove{UserID: "u1"})
	require.Error(t, err)
	require.Empty(t, f.chats.MoveChatToProjectCalls())

	f.orgs.LockUserOrgsFunc = func(context.Context, string, ...store.OrgRead) error { return nil }
	f.chats.MoveChatToProjectFunc = func(context.Context, store.ChatMove) (bool, error) { return true, nil }
	moved, err := f.svc.MoveChatToProject(ctx, store.ChatMove{UserID: "u1"})
	require.NoError(t, err)
	require.True(t, moved)
	require.Equal(t, "u1", f.orgs.LockUserOrgsCalls()[1].UserID)
}

// The unread flag and its announcement are written together; a failed
// announcement fails the write so the caller's transaction can retry it.
func TestUpdateChatUnreadAnnouncesTheFlag(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f := newFixture(t)
	f.views.GetChatFunc = func(context.Context, string) (*core.Chat, error) {
		return &core.Chat{ID: "c1", UserID: "u1", ProjectID: "p1"}, nil
	}
	f.chats.UpdateChatUnreadFunc = func(context.Context, string, bool) error { return nil }

	require.NoError(t, f.svc.UpdateChatUnread(ctx, "c1", true, "approval_required"))
	updates := f.updates.CreateUserUpdateCalls()
	require.Len(t, updates, 1)
	require.Equal(t, "u1", updates[0].Update.UserID)
	require.JSONEq(t, `{"unread":true,"reason":"approval_required","chat_id":"c1"}`, string(updates[0].Update.Data))

	f.updates.CreateUserUpdateFunc = func(context.Context, *core.UserUpdate) error { return errors.New("40001") }
	require.Error(t, f.svc.UpdateChatUnread(ctx, "c1", true, "approval_required"))
}
