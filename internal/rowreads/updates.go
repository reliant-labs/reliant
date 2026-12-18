// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Updates is the chat and user update streams' reads over one repository,
// served by chatupdates.Service: the store roles of the streaming and chat
// handlers name them beside the row reads, so they ride here rather than in a
// role of their own. The zero value reads nothing.
type Updates struct {
	repo *db.Repo
}

// UpdatesOf is the update reads over repo.
func UpdatesOf(repo *db.Repo) Updates { return Updates{repo: repo} }

func (u Updates) service() (chatupdates.Service, error) {
	if u.repo == nil || u.repo.ORM() == nil {
		return nil, ErrNoDatabase
	}
	return u.repo.UpdateWriter(), nil
}

// GetLatestUpdateSequence is the newest sequence number of a chat's stream
// (chatupdates.Service.GetLatestUpdateSequence).
func (u Updates) GetLatestUpdateSequence(ctx context.Context, chatID string) (int64, error) {
	s, err := u.service()
	if err != nil {
		return 0, err
	}
	return s.GetLatestUpdateSequence(ctx, chatID)
}

// GetChatCompactedThrough is a chat's compaction watermark
// (chatupdates.Service.GetChatCompactedThrough).
func (u Updates) GetChatCompactedThrough(ctx context.Context, chatID string) (int64, error) {
	s, err := u.service()
	if err != nil {
		return 0, err
	}
	return s.GetChatCompactedThrough(ctx, chatID)
}

// GetUpdatesSince is a chat's updates after sinceSeq, message updates
// completed with their blocks (chatupdates.Service.GetUpdatesSince).
func (u Updates) GetUpdatesSince(ctx context.Context, chatID string, sinceSeq int64, limit int) ([]core.ChatUpdate, error) {
	s, err := u.service()
	if err != nil {
		return nil, err
	}
	return s.GetUpdatesSince(ctx, chatID, sinceSeq, limit)
}

// ListErrorUpdatesInRange is the errors a page of a chat's history holds
// (chatupdates.Service.ListErrorUpdatesInRange).
func (u Updates) ListErrorUpdatesInRange(ctx context.Context, chatID string, from *time.Time, thread string, beforeSeq int64) ([]core.ChatUpdate, error) {
	s, err := u.service()
	if err != nil {
		return nil, err
	}
	return s.ListErrorUpdatesInRange(ctx, chatID, from, thread, beforeSeq)
}

// GetLatestWorkflowNodeUpdates is the newest update of each node of one
// workflow of a chat (chatupdates.Service.GetLatestWorkflowNodeUpdates).
func (u Updates) GetLatestWorkflowNodeUpdates(ctx context.Context, chatID, workflowID string) ([]core.ChatUpdate, error) {
	s, err := u.service()
	if err != nil {
		return nil, err
	}
	return s.GetLatestWorkflowNodeUpdates(ctx, chatID, workflowID)
}

// GetLatestUserUpdateSequence is the newest sequence number of a user's
// stream (chatupdates.Service.GetLatestUserUpdateSequence).
func (u Updates) GetLatestUserUpdateSequence(ctx context.Context, userID string) (int64, error) {
	s, err := u.service()
	if err != nil {
		return 0, err
	}
	return s.GetLatestUserUpdateSequence(ctx, userID)
}

// GetUserUpdatesSince is a user's updates after sinceSeq
// (chatupdates.Service.GetUserUpdatesSince).
func (u Updates) GetUserUpdatesSince(ctx context.Context, userID string, sinceSeq int64, limit int) ([]core.UserUpdate, error) {
	s, err := u.service()
	if err != nil {
		return nil, err
	}
	return s.GetUserUpdatesSince(ctx, userID, sinceSeq, limit)
}
