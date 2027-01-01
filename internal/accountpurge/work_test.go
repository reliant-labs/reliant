// Copyright (c) 2026 Reliant Labs

package accountpurge_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/accountpurge/purgetest"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// Tasks are the org's: a deleted account's tasks and comments stay, and only
// the claims that said it was working on them are released.
func TestPurge_ReleasesTheAccountsTaskClaimsAndKeepsTheOrgsTasks(t *testing.T) {
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	const gone, kept = "user-gone", "user-kept"
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := raw.Exec(q, args...)
		require.NoError(t, err, q)
	}
	rows := func(q string) []string {
		t.Helper()
		found, err := raw.Query(q)
		require.NoError(t, err)
		defer found.Close()
		var out []string
		for found.Next() {
			var s string
			require.NoError(t, found.Scan(&s))
			out = append(out, s)
		}
		require.NoError(t, found.Err())
		return out
	}

	exec(`INSERT INTO work_lanes (id, org_id, name, category, position) VALUES ('lane', 'org', 'Ready', 'ready', 0)`)
	exec(`INSERT INTO work_tasks (id, org_id, number, title, lane_id, created_by_kind, created_by_user_id)
		VALUES ('t-1', 'org', 1, 'theirs', 'lane', 'person', $1), ('t-2', 'org', 2, 'shared', 'lane', 'person', $2)`, gone, kept)
	exec(`INSERT INTO work_comments (id, org_id, task_id, author_kind, author_user_id, body)
		VALUES ('c-1', 'org', 't-1', 'person', $1, 'mine')`, gone)
	claim := `INSERT INTO work_claims (id, org_id, task_id, role, holder_kind, run_id, user_id, fence, lease_until)
		VALUES ($1, 'org', $2, $3, $4, $5, $6, $7, CASE WHEN $4 = 'run' THEN now() + interval '15 minutes' END)`
	exec(claim, "by-them", "t-1", "build", "person", "", gone, 1)
	exec(claim, "by-their-run", "t-2", "build", "run", "run-gone", gone, 1)
	exec(claim, "by-another", "t-2", "review", "person", "", kept, 2)
	exec(`INSERT INTO work_claims (id, org_id, task_id, role, holder_kind, user_id, fence, state, reason, ended_at)
		VALUES ('done-before', 'org', 't-1', 'ship', 'person', $1, 2, 'done', '', now())`, gone)

	_, err := purgetest.New(t, repo).Purge(context.Background(), gone)
	require.NoError(t, err)

	assert.Equal(t, []string{
		"by-another active ", "by-their-run released the account was deleted",
		"by-them released the account was deleted", "done-before done ",
	}, rows(`SELECT id || ' ' || state || ' ' || reason FROM work_claims ORDER BY id`))
	assert.Equal(t, []string{
		`t-1 task.claim_released system {"role": "build", "reason": "the account was deleted", "outcome": "released", "holder_kind": "person"}`,
		`t-2 task.claim_released system {"role": "build", "reason": "the account was deleted", "outcome": "released", "holder_kind": "run"}`,
	}, rows(`SELECT task_id || ' ' || type || ' ' || actor_kind || ' ' || data::text FROM work_events ORDER BY task_id`))
	assert.Equal(t, []string{"t-1 " + gone, "t-2 " + kept}, rows(`SELECT id || ' ' || created_by_user_id FROM work_tasks ORDER BY id`))
	assert.Equal(t, []string{"mine"}, rows(`SELECT body FROM work_comments`))
}

// The release takes the board before any task, as the domain does: a lane's
// removal or renumbering holds the board while it locks its tasks, and a purge
// holding one of them would deadlock with it.
func TestPurge_TakesTheTaskBoardBeforeItsTasks(t *testing.T) {
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	exec := func(q string, args ...any) {
		t.Helper()
		_, err := raw.Exec(q, args...)
		require.NoError(t, err, q)
	}
	exec(`INSERT INTO work_lanes (id, org_id, name, category, position) VALUES ('lane', 'org', 'Ready', 'ready', 0)`)
	exec(`INSERT INTO work_tasks (id, org_id, number, title, lane_id, created_by_kind, created_by_user_id)
		VALUES ('t-1', 'org', 1, 'held', 'lane', 'person', 'user-gone')`)
	exec(`INSERT INTO work_claims (id, org_id, task_id, role, holder_kind, user_id, fence)
		VALUES ('c-1', 'org', 't-1', 'build', 'person', 'user-gone', 1)`)

	mover, err := raw.Begin()
	require.NoError(t, err)
	defer func() { _ = mover.Rollback() }()
	_, err = mover.Exec(`SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, store.WorkBoardLockPrefix+"org")
	require.NoError(t, err)

	purger := purgetest.New(t, repo)
	done := make(chan error, 1)
	go func() {
		_, err := purger.Purge(context.Background(), "user-gone")
		done <- err
	}()
	testkit.Eventually(t, "the purge waits for the board", func() bool {
		var waiting int
		err := raw.QueryRow(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event = 'advisory'`).Scan(&waiting)
		return err == nil && waiting == 1
	})
	_, err = mover.Exec(`SELECT 1 FROM work_tasks WHERE id = 't-1' FOR NO KEY UPDATE NOWAIT`)
	require.NoError(t, err, "the purge holds no task while it waits")
	require.NoError(t, mover.Commit())
	require.NoError(t, testkit.Receive(t, "the purge", done))
}
