// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// orgOwnedConnection stores a connection of org-1 that admin made.
func orgOwnedConnection(t *testing.T, env *storetest.Env, admin string) *core.Connection {
	t.Helper()
	org := "org-1"
	c := newConnection(admin, "github", "org bot")
	c.OwnerKind, c.OrgID = core.ConnectionOwnerOrg, &org
	require.NoError(t, store.InsertUserConnection(context.Background(), env.ORM, c, nil, event(core.ConnectionEventCreated, admin)))
	return c
}

// fullEvent is a use of conn by user with every attribution set.
func fullEvent(conn, user, kind, chat string) core.ConnectionEvent {
	return core.ConnectionEvent{
		ConnectionID: conn, UserID: user, Kind: kind, RunID: chat, NodeID: "node-" + user, ToolCallID: "call-" + user,
		Actor: "trigger:trg-" + user, Host: "api.example.com", Method: "GET", Outcome: core.ConnectionOutcomeAllowed,
		GrantID: "grant-" + user, Principal: &core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}, ChatID: chat,
	}
}

func insertEvent(t *testing.T, env *storetest.Env, ev core.ConnectionEvent) int64 {
	t.Helper()
	id, err := store.InsertConnectionEvent(context.Background(), env.ORM, ev)
	require.NoError(t, err)
	require.NotZero(t, id)
	return id
}

func storedEvent(t *testing.T, env *storetest.Env, conn string, id int64) core.ConnectionEvent {
	t.Helper()
	evs, err := store.QueryConnectionEvents(context.Background(), env.ORM, core.ConnectionEventFilter{ConnectionID: conn, Limit: 500})
	require.NoError(t, err)
	for _, ev := range evs {
		if ev.ID == id {
			return ev
		}
	}
	t.Fatalf("event %d of %s is not stored", id, conn)
	return core.ConnectionEvent{}
}

func markAccountDeleted(t *testing.T, env *storetest.Env, user string) {
	t.Helper()
	execOrFatal(t, env, `INSERT INTO llm_usage_purged_users (user_id) VALUES ($1)`, user)
}

func TestInsertConnectionEventKeepsTheChatOnlyOnAnOrganizationsConnection(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedProjectWithChat(t, env, "proj", "chat-1")
	org := orgOwnedConnection(t, env, "ada")
	own := pinnedConnection(t, env, "dana", "mine")

	got := storedEvent(t, env, org.ID, insertEvent(t, env, fullEvent(org.ID, "dana", core.ConnectionEventUsed, "chat-1")))
	require.Equal(t, "chat-1", got.ChatID)
	require.False(t, got.PersonDeleted)
	require.False(t, got.At.IsZero())

	got = storedEvent(t, env, own.ID, insertEvent(t, env, fullEvent(own.ID, "dana", core.ConnectionEventUsed, "chat-1")))
	require.Empty(t, got.ChatID, "a personal connection's row names no chat")
	require.Equal(t, "chat-1", got.RunID, "its run stays as it was")

	got = storedEvent(t, env, org.ID, insertEvent(t, env, fullEvent(org.ID, "dana", core.ConnectionEventUsed, "chat-gone")))
	require.Empty(t, got.ChatID, "a chat that does not exist is not named")
}

// Deleting a chat for good clears it from the history and keeps the row. The
// chat's own columns are checked by assertNoRowOfChat over the whole schema.
func TestRemoveChatClearsItFromConnectionHistory(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	seedProjectWithChat(t, env, "proj", "chat-deleted")
	seedProjectWithChat(t, env, "proj-kept", "chat-kept")
	org := orgOwnedConnection(t, env, "ada")
	gone := insertEvent(t, env, fullEvent(org.ID, "dana", core.ConnectionEventUsed, "chat-deleted"))
	kept := insertEvent(t, env, fullEvent(org.ID, "dana", core.ConnectionEventUsed, "chat-kept"))

	require.NoError(t, store.RemoveChat(context.Background(), env.ORM, "chat-deleted"))
	assertNoRowOfChat(t, env, "chat-deleted", true)
	require.Equal(t, "dana", storedEvent(t, env, org.ID, gone).UserID, "the use stays")
	require.Equal(t, "chat-kept", storedEvent(t, env, org.ID, kept).ChatID)
}

// A use recorded while its chat is being deleted waits for the deletion and
// then names no chat.
func TestInsertConnectionEventDuringTheChatsDeletionNamesNoChat(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat-1")
	org := orgOwnedConnection(t, env, "ada")

	tx, err := env.SQL.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `SELECT 1 FROM chats WHERE id = 'chat-1' FOR UPDATE`)
	require.NoError(t, err)

	type result struct {
		id  int64
		err error
	}
	done := make(chan result, 1)
	go func() {
		id, err := store.InsertConnectionEvent(ctx, env.ORM, fullEvent(org.ID, "dana", core.ConnectionEventUsed, "chat-1"))
		done <- result{id, err}
	}()
	testkit.Eventually(t, "the insert waits for the chat", func() bool {
		var waiting int
		err := env.SQL.QueryRowContext(ctx, `SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE 'INSERT INTO%connection_events%'`).Scan(&waiting)
		return err == nil && waiting > 0
	})
	_, err = tx.ExecContext(ctx, `DELETE FROM chats WHERE id = 'chat-1'`)
	require.NoError(t, err)
	require.NoError(t, tx.Commit())

	got := testkit.Receive(t, "the insert", done)
	require.NoError(t, got.err)
	require.Empty(t, storedEvent(t, env, org.ID, got.id).ChatID)
}

// erasedColumns says for every column of connection_events what an
// organization keeps of a use once its person's account is deleted. A column
// added later fails the test below until it is decided here.
var erasedColumns = map[string]string{
	"id": "kept", "connection_id": "kept", "kind": "kept", "at": "kept", "method": "kept", "http_status": "kept",
	"outcome": "kept", "reason": "kept", "host": "kept",
	"user_id": "", "actor": "trigger", "person_deleted": "true",
	"chat_id": "NULL", "run_id": "NULL", "node_id": "NULL", "tool_call_id": "NULL", "grant_id": "NULL", "principal": "NULL",
}

// eventColumns is the row id as text, by column; NULL as "NULL".
func eventColumns(t *testing.T, env *storetest.Env, id int64) map[string]string {
	t.Helper()
	rows, err := env.SQL.Query(`SELECT c.column_name, to_jsonb(e) ->> c.column_name
		FROM connection_events e, information_schema.columns c
		WHERE e.id = $1 AND c.table_schema = 'public' AND c.table_name = 'connection_events'`, id)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var name string
		var value sql.NullString
		require.NoError(t, rows.Scan(&name, &value))
		if out[name] = value.String; !value.Valid {
			out[name] = "NULL"
		}
	}
	require.NoError(t, rows.Err())
	return out
}

func requireErased(t *testing.T, before, after map[string]string) {
	t.Helper()
	require.Len(t, after, len(erasedColumns), "decide in erasedColumns what a deleted account leaves of a new column")
	for column, want := range erasedColumns {
		if want == "kept" {
			require.NotEqual(t, "NULL", before[column], "the fixture leaves %s unset, so nothing is proven about it", column)
			want = before[column]
		}
		require.Equal(t, want, after[column], column)
	}
}

func TestEraseUserConnectionEventsLeavesNothingOfThePersonInAnyColumn(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat-1")
	org := orgOwnedConnection(t, env, "ada")
	ev := fullEvent(org.ID, "dana", core.ConnectionEventSent, "chat-1")
	ev.HTTPStatus, ev.Reason = 200, core.ConnectionReasonNotGranted
	sent := insertEvent(t, env, ev)
	ev.Kind, ev.Host = core.ConnectionEventDenied, "whatever-dana-typed.example"
	denied := insertEvent(t, env, ev)
	other := insertEvent(t, env, fullEvent(org.ID, "erin", core.ConnectionEventUsed, "chat-1"))
	before, beforeOther := eventColumns(t, env, sent), eventColumns(t, env, other)

	n, err := store.EraseUserConnectionEvents(ctx, env.ORM, "dana")
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	after := eventColumns(t, env, sent)
	requireErased(t, before, after)
	for column, value := range after {
		for _, trace := range []string{"dana", "chat-1"} {
			require.NotContains(t, value, trace, column)
		}
	}
	require.Equal(t, "NULL", eventColumns(t, env, denied)["host"], "a refused host is the caller's own text")
	require.Equal(t, beforeOther, eventColumns(t, env, other), "another person's row is untouched")

	n, err = store.EraseUserConnectionEvents(ctx, env.ORM, "dana")
	require.NoError(t, err)
	require.Zero(t, n, "a second pass finds nothing")
	_, err = store.EraseUserConnectionEvents(ctx, env.ORM, "")
	require.Error(t, err, "no id is never everyone without one")
}

func TestEraseUserConnectionEventsByConnection(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	org := orgOwnedConnection(t, env, "ada")
	deletedOrg := orgOwnedConnection2(t, env, "ada")
	own := pinnedConnection(t, env, "dana", "mine")
	for range 5 {
		for _, conn := range []string{org.ID, deletedOrg.ID, own.ID, "conn-gone"} {
			insertEvent(t, env, fullEvent(conn, "dana", core.ConnectionEventUsed, ""))
		}
	}
	require.NoError(t, store.SoftDeleteOwnedConnection(ctx, env.ORM, core.OrgConnectionOwner("org-1"), deletedOrg.ID, event(core.ConnectionEventDeleted, "ada")))

	// Batches of two: five rows take three.
	_, err := store.EraseUserConnectionEventsInBatches(ctx, env.ORM, "dana", 2)
	require.NoError(t, err)
	count := func(conn, where string) int {
		var n int
		require.NoError(t, env.SQL.QueryRow(`SELECT count(*) FROM connection_events WHERE connection_id = $1 AND `+where, conn).Scan(&n))
		return n
	}
	require.Equal(t, 5, count(org.ID, `person_deleted AND user_id = ''`))
	require.Equal(t, 5, count(deletedOrg.ID, `person_deleted AND user_id = ''`), "a deleted connection of the organization keeps its history too")
	require.Zero(t, count("conn-gone", `true`), "rows of a connection that went with the account go")
	require.Equal(t, 6, count(own.ID, `user_id = 'dana'`), "rows of a personal connection that exists are left")
}

// orgOwnedConnection2 is a second connection of org-1.
func orgOwnedConnection2(t *testing.T, env *storetest.Env, admin string) *core.Connection {
	t.Helper()
	org := "org-1"
	c := newConnection(admin, "github", "second bot")
	c.OwnerKind, c.OrgID = core.ConnectionOwnerOrg, &org
	require.NoError(t, store.InsertUserConnection(context.Background(), env.ORM, c, nil, event(core.ConnectionEventCreated, admin)))
	return c
}

// A run that outlives its owner's account still records what it does with an
// organization's connection, and nothing about the person, also when it reads
// the list of deleted accounts just before the deletion commits.
func TestALateUseNamesNobody(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat-1")
	org := orgOwnedConnection(t, env, "ada")
	full := fullEvent(org.ID, "dana", core.ConnectionEventSent, "chat-1")
	full.HTTPStatus, full.Reason = 200, core.ConnectionReasonNotGranted
	// Written in full, as by a server that did not see the deletion.
	before := insertEvent(t, env, full)
	columns := eventColumns(t, env, before)
	markAccountDeleted(t, env, "dana")

	late := eventColumns(t, env, insertEvent(t, env, full))
	for _, column := range []string{"id", "at"} {
		late[column] = columns[column]
	}
	requireErased(t, columns, late)

	_, err := store.InsertConnectionEvent(ctx, env.ORM, fullEvent("conn-gone", "dana", core.ConnectionEventUsed, ""))
	require.ErrorIs(t, err, core.ErrConnectionNotFound, "nothing is kept about a connection that went with the account")

	n, err := store.EraseDeletedUsersConnectionEvents(ctx, env.ORM)
	require.NoError(t, err)
	require.EqualValues(t, 1, n, "only the row written in full is left to clear")
	requireErased(t, columns, eventColumns(t, env, before))
	n, err = store.EraseDeletedUsersConnectionEvents(ctx, env.ORM)
	require.NoError(t, err)
	require.Zero(t, n)
}

func TestListChatRowsByIDReadsEachChatAsGetChatRowDoes(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedProjectWithChat(t, env, "proj", "chat-1")
	seedProjectWithChat(t, env, "proj-2", "chat-2")
	execOrFatal(t, env, `UPDATE projects SET delete_after = now() WHERE id = 'proj-2'`)

	got, err := store.ListChatRowsByID(ctx, env.ORM, []string{"chat-1", "chat-2", "chat-gone"})
	require.NoError(t, err)
	require.Len(t, got, 2)
	for id, row := range got {
		want, err := store.GetChatRow(ctx, env.ORM, id)
		require.NoError(t, err)
		require.Equal(t, want, row, id)
	}
	require.True(t, got["chat-2"].ProjectDeleted)
	none, err := store.ListChatRowsByID(ctx, env.ORM, nil)
	require.NoError(t, err)
	require.Empty(t, none)
}
