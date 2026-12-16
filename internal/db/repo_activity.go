// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatactivity"
	"github.com/reliant-labs/reliant/internal/store"
)

// ChatActivity is the chat activity announcer over r (internal/chatactivity),
// publishing what it commits through the repository's own update notifiers
// (SetUpdateNotifiers), as UpdateWriter does. It is what the packages built
// from a *Repo announce through.
func ChatActivity(r *Repo) chatactivity.Service {
	return chatactivity.NewFromORM(r.ORM(), r, repoPublisher{r})
}

// emitChatActivityIfChanged is chatactivity.Service.EmitChatActivityIfChanged
// over r, for the facade's own writers that change what a chat's activity
// reads. It goes when they leave the facade.
func (r *Repo) emitChatActivityIfChanged(ctx context.Context, chatID string) error {
	return ChatActivity(r).EmitChatActivityIfChanged(ctx, chatID)
}

// chatDeletedUnder reports whether err is a user update refused because its
// chat row is gone: the chat was deleted after it was read (a delete racing a
// state change). That is the same "nothing left to announce" as a chat that
// was already gone when read, not a failure — it was an ERROR issue per race
// (prod 6faa21ee, 4e294eda).
func chatDeletedUnder(err error) bool {
	return err != nil && orm.ConstraintName(err) == store.UserUpdateConstraintChatIDFkey
}

// chatGoneError carries a chatDeletedUnder failure out of a transaction as a
// TxOutcome, so RunTx does not log it as "Transaction failed"; errors.As and
// orm.ConstraintName still see the driver error.
type chatGoneError struct{ err error }

func (e chatGoneError) Error() string { return e.err.Error() }
func (e chatGoneError) Unwrap() error { return e.err }
func (chatGoneError) TxOutcome()      {}
