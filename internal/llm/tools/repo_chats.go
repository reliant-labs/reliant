// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
)

// RepoWithChats is the repository as the tools' roles see it: forge's handle
// (*orm.Client), the shared row reads (rowreads), the reads the roles name
// that the generated stores answer (a chat, a chat's
// pending approvals, when a person last wrote to it) and the services that
// own a role's logic (the questions in a thread subtree).
type RepoWithChats struct {
	*orm.Client
	rowreads.Reads
	rowreads.Workflows
	catalogreads.Catalog
	rowreads.MessageWrites
	rowreads.Updates
	// pub is where the question writes publish what they commit.
	pub core.UpdatePublisher
}

var _ threads.BranchSources = RepoWithChats{}

// WithChats wraps repo for a test that builds a tool's role itself, its
// writes publishing through the test database's publisher (db.TestDB.Pub). Production
// passes the app's publisher (ChatsPublishing).
func WithChats(repo *db.TestDB) RepoWithChats {
	if repo == nil {
		return ChatsPublishing(nil, nil)
	}
	// scope: test sugar; the roles built over the handle are the tools' own
	return ChatsPublishing(repo.ORM(), repo.UpdatePublisher())
}

// ChatsPublishing wraps repo for a caller that builds a tool's role itself,
// its writes publishing what they commit through pub.
func ChatsPublishing(repo *orm.Client, pub core.UpdatePublisher) RepoWithChats {
	rows := rowreads.Publishing(repo, pub)
	return RepoWithChats{Client: repo, Reads: rows.Reads, Workflows: rows.Workflows, Catalog: rows.Catalog, MessageWrites: rows.MessageWrites, Updates: rows.Updates, pub: pub}
}

// GetChat reads the chat id with its computed state.
func (r RepoWithChats) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	return chatviews.Of(r.Client).GetChat(ctx, id)
}

// GetChatRow reads a chat's own row (store.GetChatRow), which carries the
// columns the chat view leaves out.
func (r RepoWithChats) GetChatRow(ctx context.Context, id string) (*core.ChatRow, error) {
	return store.GetChatRow(ctx, r.Client, id)
}

// GetTriggerEventByChat reads the event of kind that launched chatID
// (store.GetTriggerEventByChat), for get_run.
func (r RepoWithChats) GetTriggerEventByChat(ctx context.Context, kind core.TriggerEventKind, chatID string) (*core.TriggerEvent, error) {
	return store.GetTriggerEventByChat(ctx, r.Client, kind, chatID)
}

// GetTriggerEventByChatID reads the chat's launch event.
func (r RepoWithChats) GetTriggerEventByChatID(ctx context.Context, chatID string) (*core.TriggerEvent, error) {
	return store.GetTriggerEventByChatID(ctx, r.Client, chatID)
}

// PromptedFromOutside reports whether anything outside the chat's run has
// prompted it since launch (store.PromptedFromOutside).
func (r RepoWithChats) PromptedFromOutside(ctx context.Context, chatID, seedMessageID string) (bool, error) {
	return store.PromptedFromOutside(ctx, r.Client, chatID, seedMessageID)
}

// ListPendingApprovalsByChat lists the chat's approvals that wait on a person.
func (r RepoWithChats) ListPendingApprovalsByChat(ctx context.Context, chatID string) ([]*db.Approval, error) {
	return chatviews.PendingApprovals(ctx, r.Client, chatID)
}

// LatestHumanTurnAuthor is who took the chat's latest human turn: a chat
// member's id, or "" for the owner's own message; stamped is false when the
// chat has none (chatviews.LatestHumanTurnAuthor).
func (r RepoWithChats) LatestHumanTurnAuthor(ctx context.Context, chatID string) (author string, stamped bool, err error) {
	return chatviews.LatestHumanTurnAuthor(ctx, r.Client, chatID)
}

// ChatPersonTurnAt is when a person last sent a message into the chat, or nil.
func (r RepoWithChats) ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error) {
	return chatviews.PersonTurnAt(ctx, r.Client, chatID)
}

// ResolveThreadAmbientMemoryExclusion latches a thread's ambient-memory
// exclusion once and answers the value in force.
func (r RepoWithChats) ResolveThreadAmbientMemoryExclusion(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	return chatviews.AmbientMemory(r.Client)(ctx, chatID, threadID, requested)
}

// CountUnreadRunMessages counts the messages other runs sent to an ended run's
// thread that it never answered (store.CountUnreadRunMessages), for get_run.
func (r RepoWithChats) CountUnreadRunMessages(ctx context.Context, threadID string) (int64, error) {
	return store.CountUnreadRunMessages(ctx, r.Client, threadID)
}

// ListInboxPending lists everything pending on userID across their chats
// (store.ListInboxPending), for list_inbox.
func (r RepoWithChats) ListInboxPending(ctx context.Context, userID string) ([]*core.InboxPending, error) {
	return store.ListInboxPending(ctx, r.Client, userID)
}

// ListDismissedInboxItemIDs returns which of itemIDs userID dismissed from
// their Inbox (store.ListDismissedInboxItemIDs), for list_inbox.
func (r RepoWithChats) ListDismissedInboxItemIDs(ctx context.Context, userID string, itemIDs []string) (map[string]bool, error) {
	return store.ListDismissedInboxItemIDs(ctx, r.Client, userID, itemIDs)
}

// ListPendingQuestionsInThreadSubtree lists the pending questions asked on
// threadID or below it (questions.Service).
func (r RepoWithChats) ListPendingQuestionsInThreadSubtree(ctx context.Context, chatID, threadID string) ([]store.SubtreeQuestion, error) {
	return questions.Publishing(r.Client, r.pub).ListPendingQuestionsInThreadSubtree(ctx, chatID, threadID)
}

// WithdrawAsyncQuestion withdraws a pending async question asked on threadID
// or below it (questions.Service).
func (r RepoWithChats) WithdrawAsyncQuestion(ctx context.Context, chatID, threadID, questionID, reason string) (store.WithdrawOutcome, error) {
	return questions.Publishing(r.Client, r.pub).WithdrawAsyncQuestion(ctx, chatID, threadID, questionID, reason)
}
