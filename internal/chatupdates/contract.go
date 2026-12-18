// Copyright (c) 2025 Reliant Labs

// Package chatupdates is the one writer and reader of the chat_updates and
// user_updates logs and of the hub publication that follows each write (facade
// plan: side effects and emission). An update is appended in a transaction of
// its own, or in the caller's when ctx carries one, and published to the hubs
// with orm.AfterCommit: a client is told only after the row it should read has
// committed, and an attempt that rolls back publishes nothing. The publisher is
// the server's hubs (Deps.Publisher), which the app hands every service it
// builds (app.NewUpdatePublisher, through NewFromORM). A service built over a
// *db.Repo (Over) publishes through the repository's own publisher
// (db.Repo.SetUpdatePublisher), which only the tests set.
//
// internal/architecture/chat_updates_writers_test.go still holds the single
// writer line for the chat_updates table itself: the append lives in
// internal/store, and this package is its only caller besides the message
// writer's SaveMessageAtomic.
//
//forge:provided
package chatupdates

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// Service writes the chat and user streams, publishing each update once it
// commits, and reads those streams back.
type Service interface {
	// CreateChatUpdate appends one update to chatID's stream, in ctx's
	// transaction or one of its own, and publishes it after the commit.
	//
	// A transaction of its own runs at READ COMMITTED: every update for a
	// chat is allocated from ONE counter row, and every thread, tool call and
	// sub-agent of the chat writes through it. Under SERIALIZABLE each commit
	// on that row aborts every writer waiting behind it with SQLSTATE 40001;
	// prod's reliant-pg logged thousands a day from this statement. At READ
	// COMMITTED a waiter takes the next number in its one transaction, the
	// row lock still keeps sequence order equal to commit order, and the
	// insert reads nothing but the value the upsert returned. A call that
	// joins an outer transaction inherits its isolation.
	CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error

	// CreateUserUpdate appends update to its user's stream, in ctx's
	// transaction or one of its own (READ COMMITTED, for the reason
	// CreateChatUpdate gives: one counter row per user, which every chat of
	// a multi-spawn run contends on), and publishes it after the commit. It
	// sets update.SequenceNumber, and update.ID unless the caller chose one.
	// An update refused because its chat row is gone (a delete racing the
	// write) fails with the driver's foreign-key error, which
	// orm.ConstraintName reads, and is not logged as a transaction failure:
	// the caller decides.
	CreateUserUpdate(ctx context.Context, update *core.UserUpdate) error

	// EmitNodeExecutionEvent appends a workflow node's execution state to its
	// chat's stream (a NODE_EXECUTION update keyed "<workflow>:<node>"), when
	// the node starts, makes progress or ends: eventType is "started",
	// "progress", "completed" or "failed".
	EmitNodeExecutionEvent(ctx context.Context, eventType string, state *core.NodeExecutionState) error

	// EmitChatRefetch tells clients watching chatID to re-read data of the
	// given type (chat_updates, per-chat stream).
	EmitChatRefetch(ctx context.Context, chatID string, refetchType core.RefetchType) error

	// EmitUserRefetch tells userID's clients to re-read data of the given type
	// (user_updates, global stream), scoped by opts.
	EmitUserRefetch(ctx context.Context, userID string, refetchType core.RefetchType, opts core.RefetchOpts) error

	// EmitQuestionUpdate tells clients watching chatID that a question
	// changed status (chat_updates, per-chat stream); each call is a distinct
	// entity, so the feed keeps the question's whole history.
	EmitQuestionUpdate(ctx context.Context, chatID string, update core.QuestionUpdate) error

	// GetLatestUpdateSequence is the newest sequence number of a chat's
	// stream, 0 for a chat with none: what a polling client compares its
	// cursor with.
	GetLatestUpdateSequence(ctx context.Context, chatID string) (int64, error)

	// GetChatCompactedThrough is a chat's compaction watermark: at or below
	// it the log holds only what a snapshot reads, so a replay must start at
	// or above it (store.CompactChatUpdates). 0 for a chat never compacted.
	GetChatCompactedThrough(ctx context.Context, chatID string) (int64, error)

	// GetUpdatesSince is a chat's updates after sinceSeq, oldest first, at
	// most limit of them (100 when limit <= 0). A message update written
	// without its content blocks comes back completed with them, the
	// MessageWithBlocks shape a client renders.
	GetUpdatesSince(ctx context.Context, chatID string, sinceSeq int64, limit int) ([]core.ChatUpdate, error)

	// ListErrorUpdatesInRange is the errors a page of a chat's history holds
	// (store.ErrorUpdatesInRange).
	ListErrorUpdatesInRange(ctx context.Context, chatID string, from *time.Time, thread string, beforeSeq int64) ([]core.ChatUpdate, error)

	// GetLatestWorkflowNodeUpdates is the newest NODE_EXECUTION update of
	// each node of one workflow of a chat, in sequence order: the node state
	// a run-status view starts from before it follows the chat stream. The
	// chat snapshot does not carry node state: a chat accumulates one entity
	// per node of every run it ever made, and only a view of one run reads
	// any of it.
	GetLatestWorkflowNodeUpdates(ctx context.Context, chatID, workflowID string) ([]core.ChatUpdate, error)

	// GetLatestUserUpdateSequence is the newest sequence number of a user's
	// stream, 0 for a user with none.
	GetLatestUserUpdateSequence(ctx context.Context, userID string) (int64, error)

	// GetUserUpdatesSince is a user's updates after sinceSeq, oldest first,
	// at most limit of them (100 when limit <= 0).
	GetUserUpdatesSince(ctx context.Context, userID string, sinceSeq int64, limit int) ([]core.UserUpdate, error)

	// BackfillIncompleteChatUpdateHeads walks every chat whose snapshot heads
	// its stream counter does not vouch for (store.ChatsWithIncompleteHeads),
	// in id order, batch ids at a time, and backfills each
	// (store.BackfillChatUpdateHeads), waiting pause between chats so the
	// pass never competes with live traffic for long. A chat that fails is
	// logged and skipped; the work list is the counters' state, so the next
	// pass finds it again, and a pass stopped at any point (ctx, a restart)
	// loses nothing. dev-docs/design/chat-update-heads.md, "Backfill".
	BackfillIncompleteChatUpdateHeads(ctx context.Context, batch int, pause time.Duration) (HeadsBackfillReport, error)
}

// HeadsBackfillReport is what one BackfillIncompleteChatUpdateHeads pass did.
type HeadsBackfillReport struct {
	// Backfilled is the chats made complete.
	Backfilled int
	// Failed is the chats whose backfill returned an error; the next pass
	// retries them.
	Failed int
}

// Store is the two appends. store.ChatUpdateExtStore and
// store.UserUpdateExtStore satisfy the halves.
type Store interface {
	AppendChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID, data string) (core.ChatUpdate, error)
	AppendUserUpdate(ctx context.Context, update *core.UserUpdate, callerChoseID bool) error
}

// Log reads the chat and user update logs and backfills a chat's snapshot
// heads. store.ChatUpdateExtStore and store.UserUpdateExtStore satisfy the
// halves.
type Log interface {
	LatestChatUpdateSequence(ctx context.Context, chatID string) (int64, error)
	ChatCompactedThrough(ctx context.Context, chatID string) (int64, error)
	ChatUpdatesSince(ctx context.Context, chatID string, sinceSeq int64, limit int) ([]core.ChatUpdate, error)
	ErrorUpdatesInRange(ctx context.Context, chatID string, from *time.Time, thread string, beforeSeq int64) ([]core.ChatUpdate, error)
	LatestWorkflowNodeUpdates(ctx context.Context, chatID string, workflowID string) ([]core.ChatUpdate, error)
	ChatsWithIncompleteHeads(ctx context.Context, afterChatID string, limit int) ([]string, error)
	BackfillChatUpdateHeads(ctx context.Context, chatID string) (bool, error)
	LatestUserUpdateSequence(ctx context.Context, userID string) (int64, error)
	UserUpdatesSince(ctx context.Context, userID string, sinceSeq int64, limit int) ([]core.UserUpdate, error)
}

// Messages reads what a message update written without its content blocks is
// completed with (GetUpdatesSince): the message, its blocks and their tool
// calls and attachments, its context window and its sender thread.
type Messages interface {
	FindMessage(ctx context.Context, id string) (*core.Message, error)
	ListContentBlocks(ctx context.Context, messageID string) ([]*core.MessageContentBlock, error)
	ListToolCallsByIDs(ctx context.Context, ids []string) ([]*core.ToolCall, error)
	GetAttachmentsByIDs(ctx context.Context, ids []string) ([]*core.Attachment, error)
	GetContextWindow(ctx context.Context, id string) (*core.ContextWindow, error)
	GetThread(ctx context.Context, id string) (*core.Thread, error)
}

// Tx opens the transaction an append runs in. *db.Repo satisfies it, and is what
// production hands over: its RunTx is the retry ladder (it also retries 25P02,
// a COMMIT-to-rollback and 40002, which orm.Client.RunTx does not), until
// forge's TxPolicy retries them too (plan gap G12).
type Tx interface {
	RunTx(ctx context.Context, policy orm.TxPolicy, fn func(ctx context.Context) error) error
}

// Publisher pushes a committed update to the streaming hubs. Nil publishes
// nothing (tests, the CLI).
type Publisher interface {
	PublishChat(chatID string, seq int64, update core.ChatUpdate)
	PublishUser(update *core.UserUpdate)
}

// Deps are the service's collaborators.
type Deps struct {
	Store     Store
	Log       Log
	Messages  Messages
	Tx        Tx
	Publisher Publisher
}

// NewFromORM builds the service over db's update stores and the message rows
// beside them, opening its transactions with tx.
func NewFromORM(db orm.Context, tx Tx, publisher Publisher) Service {
	logs := ormStore{store.NewChatUpdateExtStore(db), store.NewUserUpdateExtStore(db)}
	return New(Deps{
		Store:     logs,
		Log:       logs,
		Messages:  ormMessages{db: db},
		Tx:        tx,
		Publisher: publisher,
	})
}

// New builds the service over deps.
func New(deps Deps) Service {
	return &service{store: deps.Store, log: deps.Log, messages: deps.Messages, tx: deps.Tx, publisher: deps.Publisher}
}

// ormStore is Store and Log over the generated update stores.
type ormStore struct {
	store.ChatUpdateExtStore
	store.UserUpdateExtStore
}

// ormMessages is Messages over the message rows' store queries.
type ormMessages struct{ db orm.Context }

func (m ormMessages) FindMessage(ctx context.Context, id string) (*core.Message, error) {
	return store.FindMessage(ctx, m.db, id)
}

func (m ormMessages) ListContentBlocks(ctx context.Context, messageID string) ([]*core.MessageContentBlock, error) {
	return store.ListContentBlocks(ctx, m.db, messageID)
}

func (m ormMessages) ListToolCallsByIDs(ctx context.Context, ids []string) ([]*core.ToolCall, error) {
	return store.ListToolCallsByIDs(ctx, m.db, ids)
}

func (m ormMessages) GetAttachmentsByIDs(ctx context.Context, ids []string) ([]*core.Attachment, error) {
	return store.GetAttachmentsByIDs(ctx, m.db, ids)
}

func (m ormMessages) GetContextWindow(ctx context.Context, id string) (*core.ContextWindow, error) {
	return store.GetContextWindow(ctx, m.db, id)
}

func (m ormMessages) GetThread(ctx context.Context, id string) (*core.Thread, error) {
	return store.GetThread(ctx, m.db, id)
}
