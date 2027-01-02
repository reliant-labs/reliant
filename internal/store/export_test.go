// Copyright (c) 2025 Reliant Labs
package store

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// The statements the external store_test plan tests EXPLAIN, exported to them
// only.
const (
	CascadeTerminalStatusToThreadSubtreeSQL = cascadeTerminalStatusToThreadSubtreeSQL
	ReapOrphanedThreadsSQL                  = reapOrphanedThreadsSQL
	ListRunLogOrgsSQL                       = listRunLogOrgsSQL
	ListMemberAgentMessagesSQL              = listMemberAgentMessagesSQL
	MemberVisibleMessage                    = memberVisibleMessage
	ListBackgroundedProcessToolCallsSQL     = listBackgroundedProcessToolCallsSQL
	ListSpawnChildrenForThreadSQL           = listSpawnChildrenForThreadSQL
	MemoryRecentMessagesSQL                 = memoryRecentMessages + ` SELECT id FROM recent`
	MemoryTouchedMessages                   = memoryTouchedMessages
	ChatHeldAttachmentsSQL                  = chatHeldAttachmentsSQL
)

func MemberLiveRunsSQL(daemonExpr, poolExpr string) string {
	return memberLiveRunsSQL(daemonExpr, poolExpr)
}

// SharedChatsQuery is the statement ListSharedChats runs, its values written in.
func SharedChatsQuery(db orm.Context, f core.SharedChatFilters) string {
	q := db.Bun().NewSelect().Model((*ChatsWithActivity)(nil))
	for _, opt := range sharedChatsOptions(f) {
		opt(q)
	}
	return q.String()
}

// GrantedChatsQuery is the statement ListChatsGrantedTo runs, its values written in.
func GrantedChatsQuery(db orm.Context, f core.GrantedChatFilters) string {
	q := db.Bun().NewSelect().Model((*ChatsWithActivity)(nil))
	for _, opt := range grantedChatsOptions(f) {
		opt(q)
	}
	return q.String()
}

// SharedProjectsQuery is the shape of the statement ListSharedProjects runs,
// its values written in.
func SharedProjectsQuery(db orm.Context, f core.SharedProjectFilters) string {
	q := db.Bun().NewSelect().Model((*Project)(nil))
	for _, opt := range sharedProjectsOptions(f) {
		opt(q)
	}
	return q.String()
}

// ListRunsQuery is the statement ListRuns runs.
func ListRunsQuery(db orm.Context, filters core.RunListFilters) *bun.SelectQuery {
	return listRunsQuery(db, filters)
}

// EraseUserConnectionEventsInBatches is EraseUserConnectionEvents with a batch
// size a test can fill.
func EraseUserConnectionEventsInBatches(ctx context.Context, db orm.Context, userID string, batch int64) (int64, error) {
	return eraseUserConnectionEvents(ctx, db, userID, batch)
}
