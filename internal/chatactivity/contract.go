// Copyright (c) 2025 Reliant Labs

// Package chatactivity announces a chat's activity: one
// chat_activity_changed user update carrying the state the
// chats_with_activity view reports (or a state the caller fixes), written in
// a short READ COMMITTED transaction of its own and published to the user's
// hub after it commits.
//
// A chat's activity is derived (the view joins workflows, threads, approvals
// and questions), so whatever changes one of those announces the chat's
// activity after it commits, or clients show the old state until their next
// snapshot. The repository's own writers announce through it
// (internal/db's emitChatActivityIfChanged), and so do the packages that
// change what the view reads from outside the repository (questions,
// approvalclose, providerbackoff).
//
//forge:provided
package chatactivity

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Service announces chats' activity.
type Service interface {
	// EmitChatActivityIfChanged announces a chat's current activity with a
	// chat_activity_changed event. Dedup is the frontend's (activityStore
	// skips no-op updates, and an event's sequence number decides precedence
	// over list/get snapshots), so it always emits.
	//
	// Inside a transaction it is deferred until the OUTERMOST commit and
	// written in a short transaction of its own (orm.AfterCommit), and
	// returns nil once queued: the emit cannot fail the write it describes.
	// Outside a transaction it emits at once and returns the error.
	EmitChatActivityIfChanged(ctx context.Context, chatID string) error

	// EmitChatActivity writes a chat_activity_changed event carrying state
	// rather than the state the view reports now. Outside a transaction
	// only.
	EmitChatActivity(ctx context.Context, chatID string, state core.ChatActivityState) error
}

// Chats reads a chat and the activity the chats_with_activity view reports
// for it. store.ChatsWithActivityExtStore satisfies it.
type Chats interface {
	GetChat(ctx context.Context, id string) (*core.Chat, error)
	GetChatActivityState(ctx context.Context, chatID string) (core.ChatActivityState, error)
}

// Updates appends a user update built under the user's sequence lock.
// store.UserUpdateExtStore satisfies it.
type Updates interface {
	AppendUserUpdateBuiltUnderLock(ctx context.Context, userID string, build func(ctx context.Context) (*core.UserUpdate, error)) (*core.UserUpdate, error)
}

// Tx opens the transaction an announcement runs in. *db.Repo satisfies it,
// and is what production hands over: its RunTx is the retry ladder.
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Publisher pushes a committed user update to the streaming hubs. Nil
// publishes nothing (tests, the CLI).
type Publisher interface {
	PublishUser(update *core.UserUpdate)
}

// Deps are the service's collaborators.
type Deps struct {
	Chats     Chats
	Updates   Updates
	Tx        Tx
	Publisher Publisher
}

// NewFromORM builds the service over db's chat and user update stores,
// opening its transactions with tx.
func NewFromORM(db orm.Context, tx Tx, publisher Publisher) Service {
	return New(Deps{
		Chats:     store.NewChatsWithActivityExtStore(db),
		Updates:   store.NewUserUpdateExtStore(db),
		Tx:        tx,
		Publisher: publisher,
	})
}

// New builds the service over deps.
func New(deps Deps) Service {
	return &service{deps: deps}
}
