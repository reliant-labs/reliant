// Copyright (c) 2025 Reliant Labs
package messagewrite

import (
	"context"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// The row writes of a message a caller builds itself: its numbers, the row,
// its content blocks, the one-statement save of the whole message, and the
// seq counter a fork seeds. Each keeps the guards and the transaction of the
// repository write it replaces, and runs through Deps.Tx, which joins a
// transaction the caller's context already carries.

// CreateMessage writes msg with the Ordinal and Seq it carries, which must
// come from AllocateMessageOrder (never from the highest number already
// written); it raises the counters to them, so a counter is never behind a
// row. Prefer CreateNumberedMessage for a message you build yourself.
func (s *service) CreateMessage(ctx context.Context, msg *core.Message) error {
	if err := checkMessage(msg); err != nil {
		return err
	}
	// One transaction: the insert raises the ordinal and seq counters to the
	// row's numbers, and the two must not land apart.
	return s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		return s.deps.Messages.InsertMessage(ctx, msg)
	})
}

// CreateMessageOnce writes msg unless a row already holds its id, and reports
// which happened, so a caller that lost the race does not go on to write the
// rest of the message (content blocks, the chat_update) a second time. Same
// caveats as CreateMessage.
func (s *service) CreateMessageOnce(ctx context.Context, msg *core.Message) (bool, error) {
	if err := checkMessage(msg); err != nil {
		return false, err
	}
	var created bool
	err := s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		var err error
		created, err = s.deps.Messages.InsertMessageOnce(ctx, msg)
		return err
	})
	return created, err
}

func checkMessage(msg *core.Message) error {
	if msg == nil {
		return fmt.Errorf("message cannot be nil")
	}
	if msg.ID == "" {
		return fmt.Errorf("message ID cannot be empty")
	}
	if msg.ChatID == "" {
		return fmt.Errorf("message ChatID cannot be empty")
	}
	return nil
}

// AllocateMessageOrder takes the next ordinal of threadID and the next seq of
// chatID from their counters (store.AllocateMessageOrder), for a message the
// caller writes with CreateMessage. In the caller's transaction the numbers
// follow commit order and a rollback returns them; outside one they are spent
// as soon as they are taken.
func (s *service) AllocateMessageOrder(ctx context.Context, threadID, chatID string) (ordinal, seq int64, err error) {
	if threadID == "" {
		return 0, 0, fmt.Errorf("thread ID cannot be empty")
	}
	if chatID == "" {
		return 0, 0, fmt.Errorf("chat ID cannot be empty")
	}
	err = s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		ordinal, seq, err = s.deps.Order.AllocateMessageOrder(ctx, threadID, chatID)
		return err
	})
	return ordinal, seq, err
}

// CreateNumberedMessage writes msg as the next message of its thread and chat:
// it allocates msg.Ordinal and msg.Seq (AllocateMessageOrder) and inserts the
// row in one transaction, joining the caller's when ctx carries one. It is
// how a writer outside SaveMessageAtomic and SaveMessageToThread (a repair, a
// denial) appends a message it builds itself.
func (s *service) CreateNumberedMessage(ctx context.Context, msg *core.Message) error {
	if msg == nil {
		return fmt.Errorf("message cannot be nil")
	}
	return s.deps.Tx.RunTx(ctx, orm.ReadCommitted.WithRetryOn(store.RetryTxAborted), func(ctx context.Context) error {
		ordinal, seq, err := s.AllocateMessageOrder(ctx, msg.ThreadID, msg.ChatID)
		if err != nil {
			return err
		}
		msg.Ordinal, msg.Seq = ordinal, seq
		return s.CreateMessage(ctx, msg)
	})
}

// CreateContentBlock writes one content block of a message already written.
func (s *service) CreateContentBlock(ctx context.Context, block *core.MessageContentBlock) error {
	if block == nil {
		return fmt.Errorf("content block cannot be nil")
	}
	if block.ID == "" {
		return fmt.Errorf("content block ID cannot be empty")
	}
	if block.MessageID == "" {
		return fmt.Errorf("content block MessageID cannot be empty")
	}
	return s.deps.Blocks.InsertContentBlock(ctx, block)
}

// DeleteMessage deletes a message; its content blocks go with it (ON DELETE
// CASCADE). A message already gone is not an error.
func (s *service) DeleteMessage(ctx context.Context, messageID string) error {
	if messageID == "" {
		return fmt.Errorf("message ID cannot be empty")
	}
	return s.deps.Messages.RemoveMessage(ctx, messageID)
}

// SaveMessageAtomic performs the whole message write in one transaction whose
// body is a single round trip for the durable rows (store.SaveMessageAtomic,
// which explains the statement).
//
// It runs at READ COMMITTED deliberately: this write path was the hottest
// SERIALIZABLE transaction in the system and was responsible for the
// overwhelming majority of observed 40001 conflicts. It asks Deps.Tx for the
// full attempt budget and names the failures that spend it: the repository's
// (store.RetryTxAborted) and 23505 (store.RetryRacedInsert), which a seq
// collision with one of the writers that still allocate for themselves raises
// and the self-healing allocator resolves on the retry. A caller that runs it
// inside its own transaction joins it, so that caller's transaction must name
// RetryRacedInsert too.
//
// The chat_update is published (Deps.Publisher) only after the transaction
// commits. Notifying from inside would announce a sequence number a reader
// could not yet SELECT, and on rollback would announce one that never existed
// at all.
func (s *service) SaveMessageAtomic(ctx context.Context, w store.AtomicMessageWrite) (*store.AtomicMessageResult, error) {
	var result *store.AtomicMessageResult
	saveTx := orm.ReadCommitted.WithMaxAttempts(orm.DefaultTxMaxAttempts).
		WithRetryOn(store.RetryTxAborted).WithRetryOn(store.RetryRacedInsert)
	err := s.deps.Tx.RunTx(ctx, saveTx, func(txCtx context.Context) error {
		var err error
		result, err = s.deps.Messages.SaveMessageAtomic(txCtx, w)
		if err != nil {
			return err
		}
		if s.deps.Publisher != nil {
			committed := result.ChatUpdate
			if err := orm.AfterCommit(txCtx, func(context.Context) {
				s.deps.Publisher.PublishChat(committed.ChatID, committed.SequenceNumber, committed)
			}); err != nil {
				return errors.New("after-commit callback requires repository transaction")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// SeedSeqCounterForFork raises chatID's seq allocator to cover everything
// reachable through forkAtContextWindowID's chain (store.SeedSeqCounterForFork).
//
// Called when a thread is forked. Safe to call repeatedly: the GREATEST keeps
// it monotonic, so a retry or a duplicate fork cannot move the counter
// backwards.
func (s *service) SeedSeqCounterForFork(ctx context.Context, chatID, forkAtContextWindowID string) error {
	if chatID == "" {
		return fmt.Errorf("chat ID is required")
	}
	if forkAtContextWindowID == "" {
		return fmt.Errorf("fork context window ID is required")
	}
	return s.deps.Order.SeedSeqCounterForFork(ctx, chatID, forkAtContextWindowID)
}
