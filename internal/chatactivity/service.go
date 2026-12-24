// Copyright (c) 2025 Reliant Labs
package chatactivity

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

// postCommitEmitBudget bounds the chat_activity_changed write that runs after
// a transaction committed. The caller's context may be ending by then (a
// request answered, an activity finishing); the event is still owed, so the
// emit runs on a context without cancellation and with this bound instead.
const postCommitEmitBudget = 10 * time.Second

type service struct {
	deps Deps
}

// EmitChatActivityIfChanged: in a transaction the emit is deferred until the
// OUTERMOST commit and written in a short transaction of its own: it never
// runs inside the caller's. The read it needs — the chats_with_activity view,
// which joins workflows, threads, approvals and questions — taken inside a
// SERIALIZABLE writer (StartChat's launch, a workflow status change, an
// adopt) gave every such writer predicate locks across those tables, so
// concurrent launches for DIFFERENT users aborted one another with SQLSTATE
// 40001 until one exhausted its retries and StartChat failed ("internal:
// failed to create chat", 3 of 14 e2e stories in the release gate). Nothing
// about the event needs the writer's isolation: it reports state that has
// already committed.
//
// A failed post-commit emit is logged at ERROR, and clients still converge: a
// list or get reads activity from the view directly, and the stream's
// reconnect sweep re-reads the chat caches. In the gap between the two
// commits a reader sees the committed chat (or status) without its activity
// event yet; the event that follows carries a newer sequence number and the
// same or newer state.
func (s *service) EmitChatActivityIfChanged(ctx context.Context, chatID string) error {
	if orm.InTx(ctx) {
		// The callback's ctx is the one the outermost RunTx was called with:
		// it carries no transaction, so the emit opens its own.
		return orm.AfterCommit(ctx, func(committedCtx context.Context) {
			emitCtx, cancel := context.WithTimeout(context.WithoutCancel(committedCtx), postCommitEmitBudget)
			defer cancel()
			if err := s.announce(emitCtx, chatID, nil); err != nil {
				logging.ErrorContext(emitCtx, "[ActivityEvent] chat_activity_changed was not written after its change committed",
					"chatID", chatID, "error", err)
			}
		})
	}
	return s.announce(ctx, chatID, nil)
}

func (s *service) EmitChatActivity(ctx context.Context, chatID string, state core.ChatActivityState) error {
	return s.announce(ctx, chatID, &state)
}

// chatDeletedUnder reports whether err is a user update refused because its
// chat row is gone: the chat was deleted after it was read (a delete racing a
// state change). That is the same "nothing left to announce" as a chat that
// was already gone when read, not a failure — it was an ERROR issue per race
// (prod 6faa21ee, 4e294eda).
func chatDeletedUnder(err error) bool {
	return err != nil && orm.ConstraintName(err) == store.UserUpdateConstraintChatIDFkey
}

// announce writes one chat_activity_changed event for chatID in a
// transaction of its own, reporting fixed when set and otherwise the state the
// chats_with_activity view reports.
//
// READ COMMITTED, and the order inside it, are what keep the event stream
// truthful without SERIALIZABLE's predicate locks:
//  1. the chat row (its user, project and worktree);
//  2. the user's next sequence number (AppendUserUpdateBuiltUnderLock), whose
//     UPDATE … SET last_assigned_seq = last_assigned_seq + 1 RETURNING holds
//     the user's counter row until commit;
//  3. the view, read only then. Each READ COMMITTED statement sees every
//     transaction committed before it started, including whichever emit held
//     the counter before this one, so a higher sequence number never carries
//     an older reading than a lower one. Read before allocating, two emits
//     could commit a stale state at the newer number.
//
// A waiter on the counter row re-reads it and takes the next number, so this
// cannot raise 40001 (TestConcurrentUserUpdatesDoNotSerializationConflict).
// A chat deleted before its announcement is not an error: there is nothing
// left to announce.
//
// An Inbox note that cannot be read or written never costs the announcement:
// it is made again without the note, telling the clients to read their Inbox
// whether or not it changed. The note is then dropped, for it no longer says
// what they were last told.
func (s *service) announce(ctx context.Context, chatID string, fixed *core.ChatActivityState) error {
	err := s.write(ctx, chatID, fixed, s.deps.Notes.RefreshChatInboxNote)
	var unusable *inboxNoteError
	if !errors.As(err, &unusable) {
		return err
	}
	logging.WarnContext(ctx, "[ActivityEvent] The chat's inbox note is unusable; announcing the inbox as changed", "chatID", chatID, "error", err)
	if err := s.write(ctx, chatID, fixed, func(context.Context, string) (bool, error) { return true, nil }); err != nil {
		return err
	}
	if err := s.deps.Notes.ForgetChatInboxNote(ctx, chatID); err != nil {
		logging.WarnContext(ctx, "[ActivityEvent] Could not drop the chat's inbox note", "chatID", chatID, "error", err)
	}
	return nil
}

// inboxNoteError is a failure of the chat's Inbox note, not of the announcement.
type inboxNoteError struct{ err error }

func (e *inboxNoteError) Error() string { return e.err.Error() }
func (e *inboxNoteError) Unwrap() error { return e.err }

// write is one attempt at announce; moved reports whether the chat's items in
// its owner's Inbox changed.
func (s *service) write(ctx context.Context, chatID string, fixed *core.ChatActivityState, moved func(ctx context.Context, chatID string) (bool, error)) error {
	var written *core.UserUpdate
	var inboxMoved bool
	err := s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).WithRetryOn(store.RetryTxAborted), func(txCtx context.Context) error {
		written, inboxMoved = nil, false
		chat, err := s.deps.Chats.GetChat(txCtx, chatID)
		if svcerr.IsNotFound(err) {
			logging.DebugContext(txCtx, "[ActivityEvent] chat is gone; no activity to announce", "chatID", chatID)
			return nil
		}
		if err != nil {
			return fmt.Errorf("failed to get chat for activity event: %w", err)
		}
		update, err := s.deps.Updates.AppendUserUpdateBuiltUnderLock(txCtx, chat.UserID, func(lockedCtx context.Context) (*core.UserUpdate, error) {
			var state core.ChatActivityState
			if fixed != nil {
				state = *fixed
			} else {
				read, err := s.deps.Chats.GetChatActivityState(lockedCtx, chatID)
				if err != nil {
					return nil, err
				}
				state = read
			}
			data, err := json.Marshal(map[string]interface{}{
				"chat_id":         chatID,
				"activity":        state.Activity,
				"working_threads": state.WorkingThreads,
				"timestamp":       time.Now().UTC().Format(time.RFC3339),
			})
			if err != nil {
				return nil, fmt.Errorf("failed to marshal activity event data: %w", err)
			}
			return &core.UserUpdate{
				ProjectID:  &chat.ProjectID,
				WorktreeID: chat.WorktreeID,
				ChatID:     &chatID,
				UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_CHAT_ACTIVITY_CHANGED,
				EntityType: reliantv1.EntityType_ENTITY_TYPE_CHAT,
				EntityID:   chatID,
				Data:       data,
			}, nil
		})
		if chatDeletedUnder(err) {
			// The insert aborted the transaction: roll it back, and say
			// so below at DEBUG rather than as a failure.
			return err
		}
		if err != nil {
			return fmt.Errorf("failed to create activity event: %w", err)
		}
		written = update
		if err := s.publishAfterCommit(txCtx, update); err != nil {
			return err
		}
		// The append above took the user's sequence lock, so the note is read
		// after every earlier announcement committed, as the state is.
		if inboxMoved, err = moved(txCtx, chatID); err != nil {
			return &inboxNoteError{err}
		}
		if !inboxMoved {
			return nil
		}
		refetch, err := inboxRefetch(chat)
		if err != nil {
			return err
		}
		if err := s.deps.Updates.AppendUserUpdate(txCtx, refetch, false); err != nil {
			return fmt.Errorf("failed to announce the inbox change: %w", err)
		}
		return s.publishAfterCommit(txCtx, refetch)
	})
	if chatDeletedUnder(err) {
		logging.DebugContext(ctx, "[ActivityEvent] chat was deleted before its announcement; no activity to announce", "chatID", chatID)
		return nil
	}
	if err != nil {
		return err
	}
	if written != nil {
		logging.DebugContext(ctx, "[ActivityEvent] Emitted chat_activity_changed",
			"chatID", chatID, "seq", written.SequenceNumber, "inboxMoved", inboxMoved)
	}
	return nil
}

// publishAfterCommit pushes update to its user's hub once ctx's transaction commits.
func (s *service) publishAfterCommit(ctx context.Context, update *core.UserUpdate) error {
	if s.deps.Publisher == nil {
		return nil
	}
	committed := *update
	if err := orm.AfterCommit(ctx, func(context.Context) { s.deps.Publisher.PublishUser(&committed) }); err != nil {
		return fmt.Errorf("after-commit callback requires repository transaction")
	}
	return nil
}

// inboxRefetch tells the clients of chat's owner to read their Inbox again. It
// is chatupdates.EmitUserRefetch's update, written here to share the activity
// event's transaction.
func inboxRefetch(chat *core.Chat) (*core.UserUpdate, error) {
	data, err := json.Marshal(core.RefetchData{Type: core.RefetchInbox})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal the inbox refetch: %w", err)
	}
	return &core.UserUpdate{
		UserID:     chat.UserID,
		ChatID:     &chat.ID,
		UpdateType: reliantv1.UserUpdateType_USER_UPDATE_TYPE_REFETCH,
		EntityType: reliantv1.EntityType_ENTITY_TYPE_SYSTEM,
		EntityID:   string(core.RefetchInbox),
		Data:       data,
	}, nil
}
