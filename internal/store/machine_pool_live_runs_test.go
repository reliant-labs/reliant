// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const liveRunsSeed = `
INSERT INTO daemons (id, user_id, labels, created_at, updated_at) VALUES
    ('lr-a', 'test-user', '{"pool": "lr"}', now(), now()),
    ('lr-b', 'test-user', '{"pool": "lr"}', now(), now());
INSERT INTO machine_pools (id, user_id, name, selector, min_members, max_members, member_size, max_runs_per_member, created_at, updated_at) VALUES
    ('lr-pool', 'test-user', 'lr', '{"pool": "lr"}', 0, 0, '', 2, now(), now()),
    ('lr-other', 'test-user', 'other', '{"pool": "lr"}', 0, 0, '', 2, now(), now())`

// memberLiveRunsByEveryChat is the pool's live-run count as it was before it
// started from the live root workflows: every chat the pool placed on the
// member, each tested for a live newest root. The count feeds
// max_runs_per_member, so the two must agree on every kind of run.
const memberLiveRunsByEveryChat = `SELECT count(DISTINCT live.chat_id) FROM (
    SELECT ch.id AS chat_id FROM chats ch
    WHERE ch.machine_pool_id = $1 AND ch.active_daemon_id = $2 AND EXISTS (
        SELECT 1 FROM (
            SELECT w.state, w.stop_reason FROM workflows w
            WHERE w.chat_id = ch.id AND w.parent_id IS NULL
            ORDER BY w.created_at DESC LIMIT 1
        ) r
        WHERE r.state IN (1, 2) OR (r.state = 3 AND r.stop_reason = 3))
    UNION ALL
    SELECT p.chat_id FROM run_machine_placements p
    WHERE p.machine_pool_id = $1 AND p.daemon_id = $2 AND EXISTS (
        SELECT 1 FROM workflows pw WHERE pw.id = p.workflow_id
        AND (pw.state IN (1, 2) OR (pw.state = 3 AND pw.stop_reason = 3)))
) live`

// A pool's live runs on a member are the chats it placed there whose newest
// root run is live, and the chats with a live placement there, each once.
func TestMemberLiveRunsCountsEachKindOfRun(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, liveRunsSeed)

	// Workflow states and stop reasons, as stored.
	const (
		pending   = "1, 0"
		active    = "2, 0"
		completed = "3, 1"
		failed    = "3, 2"
		paused    = "3, 3"
		cancelled = "3, 4"
	)
	type run struct{ id, parent, status string } // oldest first
	type placement struct{ run, scope, pool string }
	for _, c := range []struct {
		name       string
		pool       string // the pool a trigger placed the chat by, "" for none
		daemon     string
		waiting    bool // queued for its machine
		runs       []run
		placements []placement
		want       int
	}{
		{name: "running", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", active}}, want: 1},
		{name: "pending", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", pending}}, want: 1},
		{name: "paused", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", paused}}, want: 1},
		{name: "completed", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", completed}}},
		{name: "failed", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", failed}}},
		{name: "cancelled", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", cancelled}}},
		{name: "waiting for its machine", pool: "lr-pool", daemon: "lr-a", waiting: true, runs: []run{{"r", "", pending}}, want: 1},
		{name: "no run yet", pool: "lr-pool", daemon: "lr-a"},
		{name: "running with a running child, once", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", active}, {"c", "r", active}}, want: 1},
		{name: "a live child of a finished run", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", completed}, {"c", "r", active}}},
		{name: "finished after an older run that never ended", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r1", "", pending}, {"r2", "", completed}}},
		{name: "paused after an older finished run", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r1", "", completed}, {"r2", "", paused}}, want: 1},
		{name: "two live runs of one chat, once", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r1", "", active}, {"r2", "", active}}, want: 1},
		{name: "on another member", pool: "lr-pool", daemon: "lr-b", runs: []run{{"r", "", active}}},
		{name: "another pool's", pool: "lr-other", daemon: "lr-a", runs: []run{{"r", "", active}}},
		{name: "pinned, no pool", daemon: "lr-a", runs: []run{{"r", "", active}}},
		{name: "placed by its trigger and twice by its run, once", pool: "lr-pool", daemon: "lr-a", runs: []run{{"r", "", active}},
			placements: []placement{{"r", "", "lr-pool"}, {"r", "build", "lr-pool"}}, want: 1},
		{name: "placed by its run only", runs: []run{{"r", "", active}}, placements: []placement{{"r", "", "lr-pool"}}, want: 1},
		{name: "a finished run's placement", runs: []run{{"r", "", completed}}, placements: []placement{{"r", "", "lr-pool"}}},
		{name: "a live child's placement in a finished run", runs: []run{{"r", "", completed}, {"c", "r", active}},
			placements: []placement{{"c", "", "lr-pool"}}, want: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, state, created_at, updated_at, last_active, unread, no_machine, machine_pool_id, active_daemon_id, queued_for_machine_at)
				VALUES ('lr-chat', 'run', 'test-project', 'test-user', 1, now(), now(), now(), 0, false, NULLIF($1, ''), NULLIF($2, ''), CASE WHEN $3 THEN now() END)`,
				c.pool, c.daemon, c.waiting)
			defer mustExec(t, env, `DELETE FROM chats WHERE id = 'lr-chat'`)
			for i, r := range c.runs {
				mustExec(t, env, fmt.Sprintf(`INSERT INTO workflows (id, parent_id, chat_id, workflow_name, thread, created_at, state, stop_reason, owner_user_id)
					VALUES ($1, NULLIF($2, ''), 'lr-chat', 'wf', $1, now() + $3 * interval '1 minute', %s, 'test-user')`, r.status), r.id, r.parent, i)
			}
			defer mustExec(t, env, `DELETE FROM workflows WHERE chat_id = 'lr-chat'`)
			for _, p := range c.placements {
				mustExec(t, env, `INSERT INTO run_machine_placements (workflow_id, scope, user_id, chat_id, machine_pool_id, daemon_id)
					VALUES ($1, $2, 'test-user', 'lr-chat', $3, 'lr-a')`, p.run, p.scope, p.pool)
			}

			got, err := store.CountMachinePoolMemberLiveRuns(ctx, env.ORM, "lr-pool", "lr-a")
			require.NoError(t, err)
			require.Equal(t, c.want, got)
			var everyChat int
			require.NoError(t, env.SQL.QueryRowContext(ctx, memberLiveRunsByEveryChat, "lr-pool", "lr-a").Scan(&everyChat))
			require.Equal(t, everyChat, got, "the count from live runs must be the count over every chat")

			pool, err := store.GetMachinePoolForUser(ctx, env.ORM, storetest.SeedUserID, "lr-pool")
			require.NoError(t, err)
			members, err := store.ListMachinePoolMembers(ctx, env.ORM, pool, storetest.SeedProjectID)
			require.NoError(t, err)
			require.Equal(t, c.want, liveRunsOf(members, "lr-a"), "the member list counts the same runs")
		})
	}

	// A firing waiting for trigger capacity has no chat, so it holds no slot.
	mustExec(t, env, `INSERT INTO trigger_events (id, user_id, kind, dedupe_key, occurred_at, payload, outcome, outcome_detail, created_at, capacity_released, capacity_order, capacity_project_id, capacity_workflow_ref)
		VALUES ('lr-waiting', 'test-user', 'schedule', 'lr-waiting', now(), '{}', 'pending', '', now(), false, 1, 'test-project', 'project:wf')`)
	got, err := store.CountMachinePoolMemberLiveRuns(ctx, env.ORM, "lr-pool", "lr-a")
	require.NoError(t, err)
	require.Zero(t, got)
}

// The count runs under the pool's row lock on every launch, so it must cost
// what is live now, not what the member ever ran: prod's busiest member had
// 22,552 finished chats and the read took seconds.
func TestMemberLiveRunsReadsOnlyLiveRuns(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, liveRunsSeed)
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, state, created_at, updated_at, last_active, unread, no_machine, machine_pool_id, active_daemon_id)
		SELECT 'lr-c' || n, 'run', 'test-project', 'test-user', 1, now(), now(), now(), 0, false, 'lr-pool', 'lr-a' FROM generate_series(1, 5000) n`)
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason, owner_user_id)
		SELECT id, id, 'wf', id, now(), CASE WHEN id IN ('lr-c1', 'lr-c2') THEN 2 ELSE 3 END, CASE WHEN id IN ('lr-c1', 'lr-c2') THEN 0 ELSE 1 END, user_id
		FROM chats WHERE id LIKE 'lr-c%'`)
	mustExec(t, env, `ANALYZE chats, workflows, daemons`)

	got, err := store.CountMachinePoolMemberLiveRuns(ctx, env.ORM, "lr-pool", "lr-a")
	require.NoError(t, err)
	require.Equal(t, 2, got)

	conn, err := env.SQL.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		for _, stmt := range []string{`SET plan_cache_mode = ` + mode, `PREPARE live_runs(text, text) AS SELECT ` + store.MemberLiveRunsSQL("$2", "$1")} {
			_, err := conn.ExecContext(ctx, stmt)
			require.NoError(t, err)
		}
		plan := planLines(t, ctx, conn, `EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF) EXECUTE live_runs('lr-pool', 'lr-a')`)
		_, err = conn.ExecContext(ctx, `DEALLOCATE live_runs`)
		require.NoError(t, err)

		chats := 0
		for _, line := range plan {
			if !strings.Contains(line, " on chats ch ") {
				continue
			}
			chats++
			require.Contains(t, line, "using chats_pkey", "%s: chats must be probed by key from the live runs. Plan:\n%s", mode, strings.Join(plan, "\n"))
			require.Contains(t, line, "loops=2)", "%s: one probe per live run. Plan:\n%s", mode, strings.Join(plan, "\n"))
		}
		require.Equal(t, 1, chats, "%s. Plan:\n%s", mode, strings.Join(plan, "\n"))
	}
}

func planLines(t *testing.T, ctx context.Context, conn *sql.Conn, query string) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query)
	require.NoError(t, err)
	defer rows.Close()
	var plan []string
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan = append(plan, line)
	}
	require.NoError(t, rows.Err())
	return plan
}
