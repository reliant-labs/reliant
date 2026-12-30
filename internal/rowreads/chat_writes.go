// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/chatwrite"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/store"
)

// The chat row's plain writes: creating, saving and deleting a chat, and the
// person's turn that marks it attended. The chat, launch, run and activity
// store roles name them beside the other shared row reads; each runs on the ctx it is given,
// so a chat created inside the transaction that launches it joins it.

// CreateChat inserts a chat row (store.InsertChat).
func (r Reads) CreateChat(ctx context.Context, chat *core.Chat) error {
	if r.chats == nil {
		return ErrNoDatabase
	}
	if chat == nil {
		return fmt.Errorf("chat cannot be nil")
	}
	return r.chats.InsertChat(ctx, chat)
}

// HoldEndUser holds the end user a chat is being created for until the
// transaction ctx carries ends, and reports whether it is still there
// (store.HoldEngineEndUser).
func (r Reads) HoldEndUser(ctx context.Context, id string) (bool, error) {
	if r.conn == nil {
		return false, ErrNoDatabase
	}
	return store.HoldEngineEndUser(ctx, r.conn, id)
}

// UpdateChat saves a chat row's columns (store.SaveChat).
func (r Reads) UpdateChat(ctx context.Context, chat *core.Chat) error {
	if r.chats == nil {
		return ErrNoDatabase
	}
	if chat == nil {
		return fmt.Errorf("chat cannot be nil")
	}
	if chat.ID == "" {
		return fmt.Errorf("chat ID cannot be empty")
	}
	return r.chats.SaveChat(ctx, chat)
}

// DeleteChat deletes a chat row and what cascades from it (store.RemoveChat).
func (r Reads) DeleteChat(ctx context.Context, id string) error {
	if r.chats == nil {
		return ErrNoDatabase
	}
	if id == "" {
		return fmt.Errorf("chat ID cannot be empty")
	}
	return r.chats.RemoveChat(ctx, id)
}

// RecordChatPersonTurn records that a person sent a message into chatID: from
// this turn on, its calls are attended (org-provider-accounts §11.1, I2).
func (r Reads) RecordChatPersonTurn(ctx context.Context, chatID, userID string) error {
	if r.chats == nil {
		return ErrNoDatabase
	}
	return r.chats.RecordChatPersonTurn(ctx, chatID, userID, time.Now())
}

// ChatWrites are the chat writes that announce themselves to clients: a
// chat's state, unread flag, machine pin, adoption and machine-wait flags,
// and its move to another project (internal/chatwrite, over the repository's
// transactions and update writers). The zero value writes nothing.
type ChatWrites struct {
	writes    chatwrite.Service
	writesErr error
}

// ChatWritesOf is the chat writes over repo, publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form (production: Publishing).
func ChatWritesOf(repo *db.TestDB) ChatWrites { return chatWritesOf(repo, repoPublisher(repo)) }

// chatWritesOf is the chat writes over repo, announcing through pub. A nil
// repo yields ChatWrites whose every call fails with ErrNoDatabase.
func chatWritesOf(repo orm.Context, pub core.UpdatePublisher) ChatWrites {
	if noHandle(repo) {
		return ChatWrites{}
	}
	writes, err := chatwrite.NewInstrumented(chatwrite.Deps{
		Tx:          repo,
		Chats:       store.NewChatExtStore(repo),
		Views:       store.NewChatsWithActivityExtStore(repo),
		Worktrees:   inboxWorktreesOf(repo, pub),
		Orgs:        locks.NewFromORM(repo),
		Activity:    activityOver(repo, pub),
		UserUpdates: updatesOver(repo, pub),
		Refetch:     updatesOver(repo, pub),
		Waits:       store.NewWaitExtStore(repo),
	})
	return ChatWrites{writes: writes, writesErr: err}
}

func (c ChatWrites) service() (chatwrite.Service, error) {
	if c.writesErr != nil {
		return nil, c.writesErr
	}
	if c.writes == nil {
		return nil, ErrNoDatabase
	}
	return c.writes, nil
}

// UpdateChatState updates a chat's state and emits a user update
// (chatwrite.Service).
func (c ChatWrites) UpdateChatState(ctx context.Context, chatID string, state core.ChatState, reason string) error {
	s, err := c.service()
	if err != nil {
		return err
	}
	return s.UpdateChatState(ctx, chatID, state, reason)
}

// MoveChatToProject moves an idle chat, with its plans, to another project
// under its owner's org lock (chatwrite.Service).
func (c ChatWrites) MoveChatToProject(ctx context.Context, m store.ChatMove) (bool, error) {
	s, err := c.service()
	if err != nil {
		return false, err
	}
	return s.MoveChatToProject(ctx, m)
}

// PinChatDaemonIfUnset pins an unpinned chat to daemonID and returns the pin
// the row holds afterwards (chatwrite.Service).
func (c ChatWrites) PinChatDaemonIfUnset(ctx context.Context, chatID, daemonID string) (string, error) {
	s, err := c.service()
	if err != nil {
		return "", err
	}
	return s.PinChatDaemonIfUnset(ctx, chatID, daemonID)
}

// SetChatAdopted adopts or un-adopts a chat for its owner (chatwrite.Service).
func (c ChatWrites) SetChatAdopted(ctx context.Context, chatID, userID string, adopted bool) (bool, error) {
	s, err := c.service()
	if err != nil {
		return false, err
	}
	return s.SetChatAdopted(ctx, chatID, userID, adopted)
}

// SetChatDaemonBlocked records (or clears) that the chat's run is blocked on
// its machine (chatwrite.Service).
func (c ChatWrites) SetChatDaemonBlocked(ctx context.Context, chatID string, blocked bool) error {
	s, err := c.service()
	if err != nil {
		return err
	}
	return s.SetChatDaemonBlocked(ctx, chatID, blocked)
}

// SetChatQueuedForMachine records (or clears) that the chat holds a message
// queued for its machine (chatwrite.Service).
func (c ChatWrites) SetChatQueuedForMachine(ctx context.Context, chatID string, queued bool) (bool, error) {
	s, err := c.service()
	if err != nil {
		return false, err
	}
	return s.SetChatQueuedForMachine(ctx, chatID, queued)
}

// QueueChatForMachine records that the chat holds a message queued for the
// given machine (chatwrite.Service).
func (c ChatWrites) QueueChatForMachine(ctx context.Context, chatID string, machine *core.QueuedMachine) (bool, error) {
	s, err := c.service()
	if err != nil {
		return false, err
	}
	return s.QueueChatForMachine(ctx, chatID, machine)
}

// UpdateChatUnread sets the chat's unread flag and announces it in one
// transaction (chatwrite.Service).
func (c ChatWrites) UpdateChatUnread(ctx context.Context, chatID string, unread bool, reason string) error {
	s, err := c.service()
	if err != nil {
		return err
	}
	return s.UpdateChatUnread(ctx, chatID, unread, reason)
}
