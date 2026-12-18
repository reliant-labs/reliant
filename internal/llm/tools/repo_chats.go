// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/catalogreads"
	"github.com/reliant-labs/reliant/internal/chatviews"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/questions"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// RepoWithChats is the repository as the tools' roles see it: the facade plus
// the reads the roles name that the generated stores answer (a chat, a chat's
// pending approvals, when a person last wrote to it) and the services that
// own a role's logic (the questions in a thread subtree).
type RepoWithChats struct {
	*db.Repo
	rowreads.Reads
	rowreads.Workflows
	catalogreads.Catalog
	rowreads.MessageWrites
	rowreads.Updates
}

// WithChats wraps repo for a caller that builds a tool's role itself.
func WithChats(repo *db.Repo) RepoWithChats {
	rows := rowreads.WithRepo(repo)
	return RepoWithChats{Repo: repo, Reads: rows.Reads, Workflows: rows.Workflows, Catalog: rows.Catalog, MessageWrites: rows.MessageWrites, Updates: rows.Updates}
}

// GetChat reads the chat id with its computed state.
func (r RepoWithChats) GetChat(ctx context.Context, id string) (*db.Chat, error) {
	return chatviews.Of(r.Repo).GetChat(ctx, id)
}

// ListPendingApprovalsByChat lists the chat's approvals that wait on a person.
func (r RepoWithChats) ListPendingApprovalsByChat(ctx context.Context, chatID string) ([]*db.Approval, error) {
	return chatviews.PendingApprovals(ctx, r.Repo, chatID)
}

// ChatPersonTurnAt is when a person last sent a message into the chat, or nil.
func (r RepoWithChats) ChatPersonTurnAt(ctx context.Context, chatID string) (*time.Time, error) {
	return chatviews.PersonTurnAt(ctx, r.Repo, chatID)
}

// ResolveThreadAmbientMemoryExclusion latches a thread's ambient-memory
// exclusion once and answers the value in force.
func (r RepoWithChats) ResolveThreadAmbientMemoryExclusion(ctx context.Context, chatID, threadID string, requested bool) (bool, error) {
	return chatviews.AmbientMemory(r.Repo)(ctx, chatID, threadID, requested)
}

// ListPendingQuestionsInThreadSubtree lists the pending questions asked on
// threadID or below it (questions.Service).
func (r RepoWithChats) ListPendingQuestionsInThreadSubtree(ctx context.Context, chatID, threadID string) ([]store.SubtreeQuestion, error) {
	return questions.NewFromRepo(r.Repo).ListPendingQuestionsInThreadSubtree(ctx, chatID, threadID)
}

// WithdrawAsyncQuestion withdraws a pending async question asked on threadID
// or below it (questions.Service).
func (r RepoWithChats) WithdrawAsyncQuestion(ctx context.Context, chatID, threadID, questionID, reason string) (store.WithdrawOutcome, error) {
	return questions.NewFromRepo(r.Repo).WithdrawAsyncQuestion(ctx, chatID, threadID, questionID, reason)
}
