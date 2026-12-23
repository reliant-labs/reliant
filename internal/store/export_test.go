// Copyright (c) 2025 Reliant Labs
package store

// The statements the external store_test plan tests EXPLAIN, exported to them
// only.
const (
	CascadeTerminalStatusToThreadSubtreeSQL = cascadeTerminalStatusToThreadSubtreeSQL
	ReapOrphanedThreadsSQL                  = reapOrphanedThreadsSQL
)

func MemberLiveRunsSQL(daemonExpr, poolExpr string) string {
	return memberLiveRunsSQL(daemonExpr, poolExpr)
}
