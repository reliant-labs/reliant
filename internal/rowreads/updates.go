// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// Updates is the chat and user update streams over one repository, served by
// chatupdates.Service: the store roles of the handlers and runtime activities
// name their reads and appends beside the row reads, so they ride here rather
// than in a role of their own. An append joins the transaction ctx carries and
// publishes through pub after it commits. The zero value reads and writes
// nothing.
type Updates struct {
	db  orm.Context
	pub core.UpdatePublisher
}

// UpdatesOf is the update streams over repo, publishing through the
// test database's publisher (db.TestDB.Pub): the tests' form (production: Publishing).
func UpdatesOf(repo *db.TestDB) Updates { return updatesOf(repo, repoPublisher(repo)) }

// updatesOf is the update streams over db, publishing through pub.
func updatesOf(db orm.Context, pub core.UpdatePublisher) Updates { return Updates{db: db, pub: pub} }

func (u Updates) service() (chatupdates.Service, error) {
	if noHandle(u.db) {
		return nil, ErrNoDatabase
	}
	return updatesOver(u.db, u.pub), nil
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

// CreateChatUpdate appends one update to a chat's stream and publishes it
// after the commit (chatupdates.Service.CreateChatUpdate).
func (u Updates) CreateChatUpdate(ctx context.Context, chatID string, updateType reliantv1.ChatUpdateType, entityID string, data string) error {
	s, err := u.service()
	if err != nil {
		return err
	}
	return s.CreateChatUpdate(ctx, chatID, updateType, entityID, data)
}

// CreateUserUpdate appends update to its user's stream and publishes it
// after the commit (chatupdates.Service.CreateUserUpdate).
func (u Updates) CreateUserUpdate(ctx context.Context, update *core.UserUpdate) error {
	s, err := u.service()
	if err != nil {
		return err
	}
	return s.CreateUserUpdate(ctx, update)
}

// EmitNodeExecutionEvent appends a workflow node's execution state to its
// chat's stream (chatupdates.Service.EmitNodeExecutionEvent).
func (u Updates) EmitNodeExecutionEvent(ctx context.Context, eventType string, state *core.NodeExecutionState) error {
	s, err := u.service()
	if err != nil {
		return err
	}
	return s.EmitNodeExecutionEvent(ctx, eventType, state)
}
