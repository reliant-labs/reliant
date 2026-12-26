// yours: scaffolded once, never touched again — forge will not overwrite this file
// Service implementation; canonical pattern in `forge skill load service-layer`.
//
// Package chatwrite is the chat row writes that clients are told of: a
// chat's state (archiving or reviving its worktree with it), its unread flag,
// its machine pin, adoption and machine-wait flags, each announcing the
// change in the same transaction or once it commits; and a chat's move to
// another project under its owner's org lock.
//
// forge:provided because its roles are the repository's transactions and
// user-update writer beside the generated stores: rowreads.Publishing builds
// it over an orm.Context for every consumer that takes rowreads.Repo.
//
//forge:provided
package chatwrite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/store"
)

// Deps are the service's collaborators.
type Deps struct {
	Tx          Tx
	Chats       Chats
	Views       Views
	Worktrees   Worktrees
	Orgs        Orgs
	Activity    Activity
	UserUpdates UserUpdates
	Refetch     Refetch
	Waits       Waits
}

// retried is the transaction a state or unread write runs in when its caller
// has none: READ COMMITTED with the full attempt budget, re-run on the
// failures the repository's retry ladder retries (store.RetryTxAborted).
var retried = orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted)

//forge:contract
type service struct {
	deps Deps
}

// New creates a new chatwrite service instance.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Tx == nil || deps.Chats == nil || deps.Views == nil || deps.Worktrees == nil || deps.Orgs == nil ||
		deps.Activity == nil || deps.UserUpdates == nil || deps.Refetch == nil || deps.Waits == nil {
		return nil, errors.New("chatwrite: Deps.Tx, Chats, Views, Worktrees, Orgs, Activity, UserUpdates, Refetch and Waits are required")
	}
	return &service{deps: deps}, nil
}

// chatDeletedUnder reports whether err is a user update refused because its
// chat row is gone: the chat was deleted after it was read (a delete racing a
// state change). That is "nothing left to announce", not a failure.
func chatDeletedUnder(err error) bool {
	return err != nil && orm.ConstraintName(err) == store.UserUpdateConstraintChatIDFkey
}

// UpdateChatState updates a chat's state and emits a user update. Archiving
// a chat cancels its waits and archives its worktree row when no other live
// chat shares it, and reviving one revives its archived worktree, in the same
// transaction.
func (s *service) UpdateChatState(ctx context.Context, chatID string, state core.ChatState, reason string) error {
	var chat *core.Chat
	var cancelledWaits int64
	// Admission and reclamation share the parent worktree row lock. The store
	// takes it before changing a chat binding/state; no transaction spans I/O.
	err := s.deps.Tx.RunTx(ctx, retried, func(ctx context.Context) error {
		var err error
		chat, err = s.deps.Views.GetChat(ctx, chatID)
		if err != nil {
			return fmt.Errorf("failed to get chat: %w", err)
		}
		var wt *core.Worktree
		if chat.WorktreeID != nil {
			wt, err = s.deps.Worktrees.GetWorktree(ctx, *chat.WorktreeID)
			if err != nil && !svcerr.IsNotFound(err) {
				return fmt.Errorf("get bound worktree: %w", err)
			}
		}
		name := chat.ArchivedWorktreeName
		if state == core.ChatStateArchived && name == nil && wt != nil {
			name = &wt.Name
		}
		if err := s.deps.Chats.UpdateChatState(ctx, chatID, state, name, time.Now().UTC()); err != nil {
			return err
		}
		if state == core.ChatStateArchived {
			// An archived chat has no one to deliver a wait's result to: its
			// open (and resolved, undelivered) waits are cancelled with it, so
			// none resumes a chat the user put away. After the state write,
			// whose row lock a registering wait takes too (store.AdmitWait).
			if cancelledWaits, err = s.deps.Waits.CancelChatWaits(ctx, chatID, core.WaitCancelledByChatArchived, "the chat was archived"); err != nil {
				return fmt.Errorf("cancel the chat's waits: %w", err)
			}
		}
		if wt == nil || wt.IsMain {
			return nil
		}
		if state == core.ChatStateArchived {
			live, err := s.deps.Chats.GetLiveChatIDForWorktree(ctx, wt.ID)
			if err != nil {
				return fmt.Errorf("check shared worktree: %w", err)
			}
			if live == "" && wt.DeletedAt == nil {
				// Only archive the row: the reaper still protects dirty/unpushed files.
				return s.deps.Worktrees.ArchiveWorktree(ctx, wt.ID)
			}
		} else if state == core.ChatStateIdle && chat.State == core.ChatStateArchived && wt.DeletedAt != nil {
			return s.deps.Worktrees.UnarchiveWorktree(ctx, wt.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	previousState := chat.State
	if cancelledWaits > 0 {
		if err := s.deps.Refetch.EmitChatRefetch(ctx, chatID, core.RefetchWaits); err != nil {
			logging.WarnContext(ctx, "Failed to announce the archived chat's cancelled waits", "chatID", chatID, "error", err)
		}
	}
	if chat.WorktreeID != nil {
		if err := s.deps.Refetch.EmitUserRefetch(ctx, chat.UserID, core.RefetchWorktreeChanges, core.RefetchOpts{ProjectID: &chat.ProjectID, WorktreeID: chat.WorktreeID}); err != nil {
			logging.WarnContext(ctx, "Failed to notify worktree state change", "chatID", chatID, "error", err)
		}
	}

	dataJSON, err := json.Marshal(map[string]interface{}{
		"state":          int32(state),
		"previous_state": int32(previousState),
		"reason":         reason,
		"title":          chat.Title,
		"chat_id":        chatID,
	})
	if err != nil {
		return fmt.Errorf("failed to marshal state update: %w", err)
	}

	if err := s.deps.UserUpdates.CreateUserUpdate(ctx, &core.UserUpdate{
		UserID:     chat.UserID,
		ProjectID:  &chat.ProjectID,
		WorktreeID: chat.WorktreeID,
		ChatID:     &chatID,
		UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_STATE_CHANGE,
		EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
		EntityID:   chatID,
		Data:       dataJSON,
	}); chatDeletedUnder(err) {
		logging.DebugContext(ctx, "Chat deleted before its state change was announced", "chatID", chatID, "state", state)
	} else if err != nil {
		// Log but don't fail - the state update succeeded
		logging.ErrorContext(ctx, "Failed to create user update for chat state change",
			"error", err,
			"chatID", chatID,
			"state", state)
	}

	// Also emit chat_activity_changed (with dedup) so the sidebar reflects updated activity
	if emitErr := s.deps.Activity.EmitChatActivityIfChanged(ctx, chatID); emitErr != nil {
		logging.ErrorContext(ctx, "Failed to emit activity changed on chat state change",
			"error", emitErr,
			"chatID", chatID)
	}

	logging.DebugContext(ctx, "Chat state updated",
		"chatID", chatID,
		"previousState", previousState,
		"newState", state,
		"reason", reason)

	return nil
}

// MoveChatToProject moves an idle (or errored) chat, with its plans, to
// another project. moved is false, and nothing is written, when the chat is
// gone, has left m.FromProjectID, or is not idle.
//
// It takes the owner's org lock (store.LockUserOrgs) first, before the
// chat's row lock: call it first in its transaction.
func (s *service) MoveChatToProject(ctx context.Context, m store.ChatMove) (bool, error) {
	var moved bool
	err := s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		if err := s.deps.Orgs.LockUserOrgs(ctx, m.UserID); err != nil {
			return err
		}
		var err error
		moved, err = s.deps.Chats.MoveChatToProject(ctx, m)
		return err
	})
	return moved, err
}

// PinChatDaemonIfUnset pins an unpinned chat that is on a machine to daemonID
// and returns the pin the row holds afterwards, whichever send wrote it (""
// for none). A chat that already has a pin, or has no machine by design, is
// left as it is. Clients are told of a pin this call wrote through the same
// chat_config_changed update SetChatDaemon sends, in the same transaction.
func (s *service) PinChatDaemonIfUnset(ctx context.Context, chatID, daemonID string) (string, error) {
	var stored string
	err := s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		var pinned *store.PinnedChat
		var err error
		stored, pinned, err = s.deps.Chats.PinChatDaemonIfUnset(txCtx, chatID, daemonID)
		if err != nil || pinned == nil {
			return err
		}
		data, err := json.Marshal(map[string]interface{}{"chat_id": chatID, "active_daemon_id": daemonID})
		if err != nil {
			return err
		}
		return s.deps.UserUpdates.CreateUserUpdate(txCtx, &core.UserUpdate{
			UserID:     pinned.UserID,
			ProjectID:  &pinned.ProjectID,
			ChatID:     &chatID,
			WorktreeID: pinned.WorktreeID,
			UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_CONFIG_CHANGED,
			EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
			EntityID:   chatID,
			Data:       data,
		})
	})
	return stored, err
}

// SetChatAdopted adopts or un-adopts a chat for its owner. It reports whether
// the chat exists and belongs to userID. Repeating the call is a no-op that
// still reports true. Adoption changes list_in_sidebar, so it emits
// chat_activity_changed to make the sidebar refetch.
func (s *service) SetChatAdopted(ctx context.Context, chatID, userID string, adopted bool) (bool, error) {
	var owned bool
	err := s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		ok, err := s.deps.Chats.SetChatAdopted(txCtx, chatID, userID, adopted)
		if err != nil || !ok {
			return err
		}
		owned = true
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, chatID)
	})
	return owned, err
}

// SetChatDaemonBlocked records (or clears) that the chat's run is blocked on
// a suspended or starting machine. It emits chat_activity_changed only when
// the stored value changed, so a stream of healthy tool calls costs one cheap
// UPDATE that matches no row.
func (s *service) SetChatDaemonBlocked(ctx context.Context, chatID string, blocked bool) error {
	return s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		changed, err := s.deps.Chats.SetChatDaemonBlocked(txCtx, chatID, blocked)
		if err != nil || !changed {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, chatID)
	})
}

// SetChatQueuedForMachine records (or clears) that the chat holds a message
// queued for its machine, and reports whether the stored value changed. A
// clear that reports true is a claim: exactly one of two racing deliverers
// gets it. It emits chat_activity_changed only on a change.
func (s *service) SetChatQueuedForMachine(ctx context.Context, chatID string, queued bool) (bool, error) {
	var changed bool
	err := s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		var err error
		changed, err = s.deps.Chats.SetChatQueuedForMachine(txCtx, chatID, queued)
		if err != nil || !changed {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, chatID)
	})
	return changed, err
}

// QueueChatForMachine records that the chat holds a message queued for the
// given machine (nil: the chat's pinned machine), and reports whether the
// stored row changed. Delivery waits for that machine, not just any of the
// user's. It emits chat_activity_changed only on a change.
func (s *service) QueueChatForMachine(ctx context.Context, chatID string, machine *core.QueuedMachine) (bool, error) {
	var changed bool
	err := s.deps.Tx.RunTx(ctx, orm.Serializable.WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		var err error
		changed, err = s.deps.Chats.QueueChatForMachine(txCtx, chatID, machine)
		if err != nil || !changed {
			return err
		}
		return s.deps.Activity.EmitChatActivityIfChanged(txCtx, chatID)
	})
	return changed, err
}

// UpdateChatUnread sets the unread flag on a chat and emits the user update
// that tells connected clients, in one transaction: a client never sees the
// flag change without its announcement, or the announcement without the flag.
//
// Run on its own, the transaction is retried on the repo's ladder like every
// RunTx. Inside a caller's transaction it joins it, and a failure is returned
// rather than logged and swallowed: a serialization failure (SQLSTATE 40001,
// the counter row of a user whose updates race) aborts the WHOLE transaction,
// so only the caller's RunTx can retry it, and only if the error reaches it
// (reliant #2393).
//
// A chat deleted under the update is not a failure on its own transaction:
// there is nothing left to mark. Inside a caller's transaction the refused
// write has aborted it, so the error is the caller's.
func (s *service) UpdateChatUnread(ctx context.Context, chatID string, unread bool, reason string) error {
	err := s.deps.Tx.RunTx(ctx, retried, func(txCtx context.Context) error {
		chat, err := s.deps.Views.GetChat(txCtx, chatID)
		if err != nil {
			return fmt.Errorf("failed to get chat: %w", err)
		}

		if err := s.deps.Chats.UpdateChatUnread(txCtx, chatID, unread); err != nil {
			return err
		}

		dataJSON, err := json.Marshal(map[string]interface{}{
			"unread":  unread,
			"reason":  reason,
			"chat_id": chatID,
		})
		if err != nil {
			return fmt.Errorf("failed to marshal unread update: %w", err)
		}

		return s.deps.UserUpdates.CreateUserUpdate(txCtx, &core.UserUpdate{
			UserID:     chat.UserID,
			ProjectID:  &chat.ProjectID,
			WorktreeID: chat.WorktreeID,
			ChatID:     &chatID,
			UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_STATE_CHANGE,
			EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
			EntityID:   chatID,
			Data:       dataJSON,
		})
	})
	if chatDeletedUnder(err) && !orm.InTx(ctx) {
		logging.DebugContext(ctx, "Chat deleted before its unread change was announced", "chatID", chatID, "unread", unread)
		return nil
	}
	if err != nil {
		return fmt.Errorf("update chat unread: %w", err)
	}

	logging.DebugContext(ctx, "Chat unread updated",
		"chatID", chatID,
		"unread", unread,
		"reason", reason)

	return nil
}
