// Copyright (c) 2026 Reliant Labs
package accountpurge_test

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accountpurge"
	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// seedConnectionHistory gives user a personal connection and an organization's
// connection made by an admin, with a use of each and an admin's use beside it.
func seedConnectionHistory(t *testing.T, d *sql.DB, user string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status) VALUES
		('conn-own', 'user', $1, NULL, 'github', 'api_key', 'mine', 'active'),
		('conn-org', 'org', 'ada', 'org-1', 'github', 'api_key', 'org bot', 'active')`, user)
	mustExec(t, d, `INSERT INTO connection_events (connection_id, user_id, kind, actor, run_id, chat_id) VALUES
		('conn-own', $1, 'used', 'worker', 'chat-1', NULL),
		('conn-org', $1, 'used', 'user:' || $1, 'chat-1', 'chat-1'),
		('conn-org', 'ada', 'used', 'user:ada', 'chat-2', 'chat-2')`, user)
}

func historyCount(t *testing.T, d *sql.DB, where string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, d.QueryRow(`SELECT count(*) FROM connection_events WHERE `+where, args...).Scan(&n))
	return n
}

const erasedOrgRow = `connection_id = 'conn-org' AND person_deleted AND user_id = '' AND actor = 'user' AND run_id IS NULL AND chat_id IS NULL`

func requireHistoryErased(t *testing.T, d *sql.DB, user string) {
	t.Helper()
	require.Equal(t, 1, historyCount(t, d, erasedOrgRow), "the organization keeps the use, without the person")
	require.Zero(t, historyCount(t, d, `connection_id = 'conn-own'`), "uses of a personal connection go")
	require.Zero(t, historyCount(t, d, `connection_events::text LIKE '%' || $1 || '%'`, user))
	require.Equal(t, 1, historyCount(t, d, `user_id = 'ada' AND chat_id = 'chat-2' AND NOT person_deleted`), "another person's row is untouched")
}

// connectionHistory is a ConnectionHistory a test programs.
type connectionHistory func(ctx context.Context, userID string) (int64, error)

func (f connectionHistory) EraseUserConnectionEvents(ctx context.Context, userID string) (int64, error) {
	return f(ctx, userID)
}

func TestPurge_ConnectionHistoryStaysWithTheOrganizationWithoutThePerson(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	seedConnectionHistory(t, rawDB, "dana")

	_, err := purgetest.New(t, repo).Purge(context.Background(), "dana")
	require.NoError(t, err)
	requireHistoryErased(t, rawDB, "dana")
}

// Someone else's use of an organization's connection in a chat of the deleted
// person stays theirs, and no longer names the chat.
func TestPurge_AnotherPersonsUseInTheDeletedPersonsChatNoLongerNamesIt(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	_, gone := seedChatOwner(t, rawDB, "dana")
	_, kept := seedChatOwner(t, rawDB, "erin")
	for _, chat := range []string{gone, kept} {
		mustExec(t, rawDB, `INSERT INTO connection_events (connection_id, user_id, kind, actor, chat_id) VALUES ('conn-org', 'ada', 'used', 'user:ada', $1)`, chat)
	}

	_, err := purgetest.New(t, repo).Purge(context.Background(), "dana")
	require.NoError(t, err)
	require.Equal(t, 2, historyCount(t, rawDB, `user_id = 'ada' AND NOT person_deleted`))
	require.Zero(t, historyCount(t, rawDB, `chat_id = $1`, gone))
	require.Equal(t, 1, historyCount(t, rawDB, `chat_id = $1`, kept))
}

// beforeExec runs hook before the purge's statement query.
type beforeExec struct {
	accountpurge.DB
	query string
	hook  func()
}

func (b *beforeExec) Exec(ctx context.Context, query string, args ...interface{}) (sql.Result, error) {
	if query == b.query {
		b.hook()
	}
	return b.DB.Exec(ctx, query, args...)
}

// Someone else's use recorded after the purge cleared the chats from the
// history and before it deletes them names no chat either: it waits for the
// purge.
func TestPurge_AUseRecordedJustBeforeTheChatsGoDoesNotNameTheirs(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	_, chat := seedChatOwner(t, rawDB, "dana")
	mustExec(t, rawDB, `INSERT INTO connections (id, owner_kind, user_id, org_id, integration_id, auth_kind, name, status)
		VALUES ('conn-org', 'org', 'ada', 'org-1', 'github', 'api_key', 'org bot', 'active')`)

	recorded := make(chan error, 1)
	reached := false
	purger := purgetest.New(t, repo, func(d *accountpurge.Deps) {
		d.DB = &beforeExec{DB: d.DB, query: `DELETE FROM chats WHERE user_id = $1`, hook: func() {
			reached = true
			go func() {
				_, err := store.InsertConnectionEvent(ctx, repo.ORM(), core.ConnectionEvent{
					ConnectionID: "conn-org", UserID: "ada", Kind: core.ConnectionEventUsed, Actor: "worker", RunID: "run-1", ChatID: chat,
				})
				recorded <- err
			}()
			testkit.Eventually(t, "the use is recorded, or waits for the chat", func() bool {
				var waiting int
				err := rawDB.QueryRow(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
					AND wait_event_type = 'Lock' AND query LIKE 'INSERT INTO%connection_events%'`).Scan(&waiting)
				return err == nil && (waiting > 0 || len(recorded) > 0)
			})
		}}
	})
	_, err := purger.Purge(ctx, "dana")
	require.NoError(t, err)
	require.True(t, reached, "the purge no longer deletes the chats with this statement")
	require.NoError(t, testkit.Receive(t, "the use", recorded))
	require.Equal(t, 1, historyCount(t, rawDB, `user_id = 'ada' AND run_id = 'run-1'`), "the use is kept")
	require.Zero(t, historyCount(t, rawDB, `chat_id IS NOT NULL`), "a deleted chat is not named")
}

// A server that stops, or a database that fails, after the purge committed and
// before the history is erased: the deletion stands, and the repeating job
// finishes the rest from the list of deleted accounts.
func TestPurge_AnErasureCutShortIsFinishedByTheRepeatingJob(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	seedConnectionHistory(t, rawDB, "dana")

	committed := false
	purger := purgetest.New(t, repo, func(d *accountpurge.Deps) {
		d.ConnectionHistory = connectionHistory(func(_ context.Context, userID string) (int64, error) {
			// Read on another connection: the purge is committed by now.
			var listed, personal int
			require.NoError(t, rawDB.QueryRow(`SELECT
				(SELECT count(*) FROM llm_usage_purged_users WHERE user_id = $1),
				(SELECT count(*) FROM connections WHERE user_id = $1)`, userID).Scan(&listed, &personal))
			committed = listed == 1 && personal == 0
			return 0, errors.New("the server stopped")
		})
	})
	_, err := purger.Purge(ctx, "dana")
	require.NoError(t, err, "the erasure cannot fail the deletion")
	require.True(t, committed, "the erasure starts after the commit, with the person on the list")
	require.Equal(t, 2, historyCount(t, rawDB, `user_id = 'dana'`), "nothing was erased yet")

	_, err = db.TestConnections(t, repo).EraseDeletedUsersConnectionEvents(ctx)
	require.NoError(t, err)
	requireHistoryErased(t, rawDB, "dana")
}

// A purge that rolls back erases nothing and lists nobody as deleted.
func TestPurge_ARolledBackPurgeLeavesTheConnectionHistory(t *testing.T) {
	repo, rawDB, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	seedConnectionHistory(t, rawDB, "dana")

	erased := false
	purger := purgetest.New(t, repo, func(d *accountpurge.Deps) {
		d.Connections = failingCredentials{d.Connections}
		d.ConnectionHistory = connectionHistory(func(context.Context, string) (int64, error) {
			erased = true
			return 0, nil
		})
	})
	_, err := purger.Purge(ctx, "dana")
	require.Error(t, err)
	require.False(t, erased)
	_, err = db.TestConnections(t, repo).EraseDeletedUsersConnectionEvents(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, historyCount(t, rawDB, `user_id = 'dana'`))
}

type failingCredentials struct{ accountpurge.Credentials }

func (failingCredentials) PurgeUser(context.Context, string) (int64, error) {
	return 0, errors.New("connections cannot be deleted")
}
