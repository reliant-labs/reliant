// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
)

// MessageWrites is the message row writes over one repository, served by
// messagewrite.Service: the store roles that resolve a thread also number,
// write and fork its messages (threads.Repository and the handler roles
// beside it), so the writes ride beside the reads rather than in a role of
// their own. Every write runs through the repository's RunTx, which joins a
// transaction the caller's context already carries, and SaveMessageAtomic
// announces its chat update through pub after the commit. The zero value
// writes nothing.
type MessageWrites struct {
	db  orm.Context
	pub core.UpdatePublisher
}

// MessageWritesOf is the message writes over repo, publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form (production: Publishing).
func MessageWritesOf(repo *db.TestDB) MessageWrites {
	return messageWritesOf(repo, repoPublisher(repo))
}

// messageWritesOf is the message writes over db, publishing through pub.
func messageWritesOf(db orm.Context, pub core.UpdatePublisher) MessageWrites {
	return MessageWrites{db: db, pub: pub}
}

func (w MessageWrites) writer() (messagewrite.Service, error) {
	if noHandle(w.db) {
		return nil, ErrNoDatabase
	}
	return messagewrite.NewFromORM(w.db, w.pub), nil
}

// CreateMessage writes msg with the numbers it carries
// (messagewrite.Service.CreateMessage).
func (w MessageWrites) CreateMessage(ctx context.Context, msg *core.Message) error {
	s, err := w.writer()
	if err != nil {
		return err
	}
	return s.CreateMessage(ctx, msg)
}

// CreateMessageOnce writes msg unless its id is taken, and reports which
// happened (messagewrite.Service.CreateMessageOnce).
func (w MessageWrites) CreateMessageOnce(ctx context.Context, msg *core.Message) (bool, error) {
	s, err := w.writer()
	if err != nil {
		return false, err
	}
	return s.CreateMessageOnce(ctx, msg)
}

// AllocateMessageOrder takes a message's ordinal and seq from their counters
// (messagewrite.Service.AllocateMessageOrder).
func (w MessageWrites) AllocateMessageOrder(ctx context.Context, threadID, chatID string) (ordinal, seq int64, err error) {
	s, err := w.writer()
	if err != nil {
		return 0, 0, err
	}
	return s.AllocateMessageOrder(ctx, threadID, chatID)
}

// CreateNumberedMessage writes msg as the next message of its thread and chat
// (messagewrite.Service.CreateNumberedMessage).
func (w MessageWrites) CreateNumberedMessage(ctx context.Context, msg *core.Message) error {
	s, err := w.writer()
	if err != nil {
		return err
	}
	return s.CreateNumberedMessage(ctx, msg)
}

// CreateContentBlock writes one block of a message already written
// (messagewrite.Service.CreateContentBlock).
func (w MessageWrites) CreateContentBlock(ctx context.Context, block *core.MessageContentBlock) error {
	s, err := w.writer()
	if err != nil {
		return err
	}
	return s.CreateContentBlock(ctx, block)
}

// DeleteMessage deletes a message and its blocks
// (messagewrite.Service.DeleteMessage).
func (w MessageWrites) DeleteMessage(ctx context.Context, messageID string) error {
	s, err := w.writer()
	if err != nil {
		return err
	}
	return s.DeleteMessage(ctx, messageID)
}

// SaveMessageAtomic writes a whole message in one statement and announces its
// chat update after the commit (messagewrite.Service.SaveMessageAtomic).
func (w MessageWrites) SaveMessageAtomic(ctx context.Context, msg db.AtomicMessageWrite) (*db.AtomicMessageResult, error) {
	s, err := w.writer()
	if err != nil {
		return nil, err
	}
	return s.SaveMessageAtomic(ctx, msg)
}

// SeedSeqCounterForFork raises a chat's seq counter over the history a fork
// inherits (messagewrite.Service.SeedSeqCounterForFork).
func (w MessageWrites) SeedSeqCounterForFork(ctx context.Context, chatID, forkAtContextWindowID string) error {
	s, err := w.writer()
	if err != nil {
		return err
	}
	return s.SeedSeqCounterForFork(ctx, chatID, forkAtContextWindowID)
}
