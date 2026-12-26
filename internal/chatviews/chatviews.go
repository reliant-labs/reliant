// Copyright (c) 2025 Reliant Labs

// Package chatviews finds the chat reader of a store a caller already holds.
//
// The activities and the run-event emitter take one store value for everything
// they touch, and read a chat's computed state (activity, main thread, run)
// beside it. Of derives that read from the store they were given instead of
// widening each of their ~25 constructors: the store itself when it reads
// chats (a fake that programs GetChat), else the generated chat store over the
// store when it is a database handle (an orm.Context), else a reader that
// fails every read. A caller that holds the handle itself takes the typed
// forms: Over, PendingApprovals, PersonTurnAt and AmbientMemoryOver.
//
//forge:exclude-contract: a function over a store handle; nothing to fake behind it
package chatviews

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Chats reads a chat with its computed state, with no owner check, inside the
// ambient transaction when ctx carries one. It is the concrete value Of
// returns, so no package declares an interface the module's stores satisfy
// by accident.
type Chats struct {
	get func(ctx context.Context, id string) (*core.Chat, error)
}

// GetChat reads the chat id.
func (c Chats) GetChat(ctx context.Context, id string) (*core.Chat, error) { return c.get(ctx, id) }

// ErrNoChatReads is what the reader of a store with no chat reads answers.
var ErrNoChatReads = errors.New("chatviews: the store reads no chats")

// Of is the chat reader of s: s itself when it reads chats (a fake that
// programs GetChat), else Over the database handle s is (an orm.Context), else
// a reader that fails every read.
func Of(s any) Chats {
	if r, ok := s.(interface {
		GetChat(ctx context.Context, id string) (*core.Chat, error)
	}); ok {
		return Chats{get: r.GetChat}
	}
	if db, ok := s.(orm.Context); ok {
		return Over(db)
	}
	return Over(nil)
}

// Over is the chat reader over db: the generated chat store, or a reader that
// fails every read when db is nil.
func Over(db orm.Context) Chats {
	if noHandle(db) {
		return Chats{get: func(context.Context, string) (*core.Chat, error) { return nil, ErrNoChatReads }}
	}
	return Chats{get: store.NewChatsWithActivityExtStore(db).GetChat}
}

// PendingApprovals reads the chat's unresolved approvals through the generated
// approval store over db, or fails when db is nil.
func PendingApprovals(ctx context.Context, db orm.Context, chatID string) ([]*core.Approval, error) {
	if noHandle(db) {
		return nil, ErrNoChatReads
	}
	return store.NewApprovalExtStore(db).ListPendingApprovalsByChat(ctx, chatID)
}

// PersonTurnAt is when a person last sent a message into the chat, read through
// the generated chat store over db, or an error when db is nil.
func PersonTurnAt(ctx context.Context, db orm.Context, chatID string) (*time.Time, error) {
	if noHandle(db) {
		return nil, ErrNoChatReads
	}
	return store.NewChatExtStore(db).ChatPersonTurnAt(ctx, chatID)
}

// LatestHumanTurnAuthor is who took the chat's latest human turn: a chat
// member's id, or "" for the owner's own message; stamped is false when the
// chat has none (store.LatestHumanTurnAuthor). An error when db is nil.
func LatestHumanTurnAuthor(ctx context.Context, db orm.Context, chatID string) (author string, stamped bool, err error) {
	if noHandle(db) {
		return "", false, ErrNoChatReads
	}
	return store.LatestHumanTurnAuthor(ctx, db, chatID)
}

// UnattributedSinceOwnerTurn reports whether a message nobody is named on
// prompted the chat since its owner last wrote
// (store.UnattributedSinceOwnerTurn). An error when db is nil.
func UnattributedSinceOwnerTurn(ctx context.Context, db orm.Context, chatID string) (bool, error) {
	if noHandle(db) {
		return false, ErrNoChatReads
	}
	return store.UnattributedSinceOwnerTurn(ctx, db, chatID)
}

// AmbientMemory latches a thread's ambient-memory exclusion: through s itself
// when it latches one (a fake), else AmbientMemoryOver the database handle s
// is (an orm.Context), else a latch that fails every call.
func AmbientMemory(s any) func(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	if r, ok := s.(interface {
		ResolveThreadAmbientMemoryExclusion(context.Context, string, string, bool) (bool, error)
	}); ok {
		return r.ResolveThreadAmbientMemoryExclusion
	}
	if db, ok := s.(orm.Context); ok {
		return AmbientMemoryOver(db)
	}
	return AmbientMemoryOver(nil)
}

// AmbientMemoryOver latches a thread's ambient-memory exclusion through the
// generated thread store over db, or fails every call when db is nil.
func AmbientMemoryOver(db orm.Context) func(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	if noHandle(db) {
		return func(context.Context, string, string, bool) (bool, error) { return false, ErrNoChatReads }
	}
	return store.NewThreadExtStore(db).ResolveThreadAmbientMemoryExclusion
}

// noHandle reports whether db holds no database: a nil interface, a nil
// pointer in one, or a *db.TestDB with no client (a test's zero database).
func noHandle(db orm.Context) bool {
	if db == nil {
		return true
	}
	if v := reflect.ValueOf(db); v.Kind() == reflect.Pointer && v.IsNil() {
		return true
	}
	c, ok := db.(interface{ ORM() *orm.Client })
	return ok && c.ORM() == nil
}
