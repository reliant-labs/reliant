// Copyright (c) 2025 Reliant Labs
package db

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// episodeMixSeed is one random history for each of 30 automations: %s is the
// firings as (trigger, n, kind). Two firings share each occurred_at, so id
// breaks the tie at every boundary.
const episodeMixSeed = `
INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active, is_forge)
VALUES ('mix-p', 'p', '/mix', 'mix-u', true, now(), now(), now(), false);

INSERT INTO triggers (id, user_id, project_id, name, kind, enabled, workflow, presets, params, message, config, created_at, updated_at, notify_on_complete, acting_identity)
SELECT 'mix-t' || k, 'mix-u', 'mix-p', 'trigger ' || k, 'schedule', true, 'wf', '[]', '{}', '', '{}', now(), now(), false, 'owner'
FROM generate_series(0, 29) k;

CREATE TEMP TABLE mix (t integer, n integer, kind text);
INSERT INTO mix VALUES %s;

INSERT INTO chats (id, title, project_id, user_id, state, workflow_id, created_at, updated_at, last_active, unread, no_machine)
SELECT 'mix-c' || t || '-' || n, 'run', 'mix-p', 'mix-u', 1, 'mix-c' || t || '-' || n, now(), now(), now(), 0, false
FROM mix WHERE kind NOT IN ('skipped', 'failed');

INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, completed_at, state, stop_reason, owner_user_id)
SELECT 'mix-c' || t || '-' || n, 'mix-c' || t || '-' || n, 'wf', 'mix-c' || t || '-' || n, now(),
       CASE WHEN kind = 'live' THEN NULL ELSE now() END,
       CASE WHEN kind = 'live' THEN 2 ELSE 3 END,
       CASE WHEN kind = 'live' THEN 0 WHEN kind LIKE '%%fail%%' THEN 2 ELSE 1 END, 'mix-u'
FROM mix WHERE kind NOT IN ('skipped', 'failed');

INSERT INTO attention_actors (run_id, chat_id, user_id, project_id, incident_key, started_at, started_at_ns, finished)
SELECT 'mix-a' || t || '-' || n, 'mix-c' || t || '-' || n, 'mix-u', 'mix-p', 'key', now(), 1, true
FROM mix WHERE kind LIKE 'managed%%';

INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, payload, outcome, outcome_detail, chat_id, created_at, capacity_released, run_status, run_outcome)
SELECT 'mix-e' || t || '-' || n, 'mix-t' || t, 'mix-u', 'schedule', 'mix-' || t || '-' || n,
       '2026-01-05 09:00+00'::timestamptz + (n / 2) * interval '1 minute', '{}',
       CASE WHEN kind LIKE 'skipped%%' THEN 'skipped' WHEN kind = 'failed' THEN 'failed' ELSE 'launched' END, '',
       CASE WHEN kind NOT IN ('skipped', 'failed') THEN 'mix-c' || t || '-' || n END, now(), false,
       CASE WHEN kind IN ('ok', 'handled fail', 'managed ok', 'declared skip') THEN 'completed' WHEN kind IN ('run fail', 'managed fail') THEN 'failed' END,
       CASE kind WHEN 'handled fail' THEN 'failure_handled' WHEN 'declared skip' THEN 'skipped' END
FROM mix;
`

// The Inbox's episode reads find each episode without walking its skipped
// firings, and must still return exactly the firings FiringsSinceLast… do,
// less the skipped ones past the window: the same success ends the episode,
// and the cap still counts the skipped firings it no longer returns. Small
// caps, so that boundary falls among every kind of firing, on both sides of
// the newest success.
func TestInboxEpisodesAreTheFullEpisodesTrimmed(t *testing.T) {
	t.Parallel()

	repo, raw, cleanup := SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()

	rng := rand.New(rand.NewSource(20261222))
	kinds := []string{"skipped with chat", "failed", "run fail", "handled fail", "live", "ok", "unrecorded ok", "unrecorded fail", "managed ok", "managed fail", "declared skip",
		// Again, so that enough episodes outlast the window.
		"failed", "run fail"}
	var ids, mix []string
	for tr := range 30 {
		ids = append(ids, fmt.Sprintf("mix-t%d", tr))
		// From no skipped firings to nearly nothing else.
		skippedOf10 := tr % 10
		for n := range 40 {
			kind := "skipped"
			if rng.Intn(10) >= skippedOf10 {
				kind = kinds[rng.Intn(len(kinds))]
			}
			mix = append(mix, fmt.Sprintf("(%d, %d, '%s')", tr, n, kind))
		}
	}
	// One connection: the seed's temporary table lives on it.
	raw.SetMaxOpenConns(1)
	_, err := raw.ExecContext(ctx, fmt.Sprintf(episodeMixSeed, strings.Join(mix, ", ")))
	require.NoError(t, err)

	cut, trimmed := 0, 0
	for _, per := range []int{1, 2, 7, 15, 39, 40, 500} {
		for _, window := range []int{3, 10} {
			full, err := store.FiringsSinceLastUnmanagedSuccess(ctx, repo.ORM(), "mix-u", ids, per)
			require.NoError(t, err)
			got, err := store.InboxEpisodes(ctx, repo.ORM(), "mix-u", ids, per, window)
			require.NoError(t, err)
			for _, id := range ids {
				want := trimEpisode(full[id], window)
				require.Equal(t, want, idsOfEvents(got[id]), "%s, cap %d, window %d", id, per, window)
				if len(full[id]) == per {
					cut++
				}
				if len(want) < len(full[id]) {
					trimmed++
				}
			}
		}
		full, err := store.FiringsSinceLastSuccess(ctx, repo.ORM(), "mix-u", ids, per)
		require.NoError(t, err)
		got, err := store.InboxEpisodeFailures(ctx, repo.ORM(), "mix-u", ids, per)
		require.NoError(t, err)
		for _, id := range ids {
			require.Equal(t, trimEpisode(full[id], 0), idsOfEvents(got[id]), "%s, cap %d, failures", id, per)
		}
	}
	require.Greater(t, cut, 100, "the cap must end many of these episodes, or it was not tested")
	require.Greater(t, trimmed, 100, "many of these episodes must hold skipped firings past the window")
}

// Every scan must scope events, not just the requested trigger IDs. Include
// foreign events on the same trigger to exercise the denormalized user_id
// guards independently, and a foreign trigger requested alongside our own.
func TestInboxEpisodeReadsAreScopedToUser(t *testing.T) {
	t.Parallel()

	repo, raw, cleanup := SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	_, err := raw.ExecContext(ctx, `
INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active, is_forge)
SELECT 'scope-p-' || u, 'p', '/scope/' || u, u, true, now(), now(), now(), false
FROM unnest(ARRAY['scope-owner', 'scope-foreign']) u;
INSERT INTO triggers (id, user_id, project_id, name, kind, enabled, workflow, presets, params, message, config, created_at, updated_at, notify_on_complete, acting_identity)
SELECT 'scope-t-' || u, u, 'scope-p-' || u, 'trigger', 'schedule', true, 'wf', '[]', '{}', '', '{}', now(), now(), false, 'owner'
FROM unnest(ARRAY['scope-owner', 'scope-foreign']) u;
INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, payload, outcome, outcome_detail, created_at, capacity_released, run_status)
SELECT 'scope-e' || n, 'scope-t-scope-owner', 'scope-owner', 'schedule', 'scope-' || n,
       '2026-01-05 09:00+00'::timestamptz + n * interval '1 minute', '{}',
       CASE WHEN n = 0 THEN 'launched' WHEN n > 0 AND n % 2 = 0 THEN 'skipped' ELSE 'failed' END,
       '', now(), false, CASE WHEN n = 0 THEN 'completed' END
FROM generate_series(-1, 8) n;
`)
	require.NoError(t, err)

	check := func() {
		t.Helper()
		for _, tc := range []struct {
			cap      int
			failures []string
		}{
			{4, []string{"scope-e7", "scope-e5"}},
			{6, []string{"scope-e7", "scope-e5", "scope-e3"}},
			{20, []string{"scope-e7", "scope-e5", "scope-e3", "scope-e1"}},
		} {
			ids := []string{"scope-t-scope-owner", "scope-t-scope-foreign"}
			episodes, err := store.InboxEpisodes(ctx, repo.ORM(), "scope-owner", ids, tc.cap, 2)
			require.NoError(t, err)
			want := append([]string{"scope-e8", "scope-e7", "scope-e6"}, tc.failures[1:]...)
			require.Equal(t, want, idsOfEvents(episodes[ids[0]]), "episodes cap %d", tc.cap)
			require.Empty(t, episodes[ids[1]], "foreign trigger must not return events")
			failures, err := store.InboxEpisodeFailures(ctx, repo.ORM(), "scope-owner", ids, tc.cap)
			require.NoError(t, err)
			require.Equal(t, tc.failures, idsOfEvents(failures[ids[0]]), "failures cap %d", tc.cap)
			require.Empty(t, failures[ids[1]], "foreign trigger must not return events")
		}
	}
	check()

	// Foreign failures would leak through kept; foreign skipped rows would
	// consume the cap or the skipped window even when they are not returned.
	_, err = raw.ExecContext(ctx, `
INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, payload, outcome, outcome_detail, created_at, capacity_released)
SELECT 'scope-foreign-' || tr || '-' || n, 'scope-t-' || tr, 'scope-foreign', 'schedule', 'scope-foreign-' || tr || '-' || n,
       '2026-01-05 09:00:30+00'::timestamptz + n * interval '1 minute', '{}',
       CASE WHEN n % 2 = 0 THEN 'skipped' ELSE 'failed' END, '', now(), false
FROM unnest(ARRAY['scope-owner', 'scope-foreign']) tr, generate_series(1, 9) n;
`)
	require.NoError(t, err)
	check()

	// Test success isolation separately so an incorrect success boundary
	// cannot hide an incorrect cap or kept-row scan in the previous phase.
	_, err = raw.ExecContext(ctx, `
INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, payload, outcome, outcome_detail, created_at, capacity_released, run_status)
SELECT 'scope-success-' || tr, 'scope-t-' || tr, 'scope-foreign', 'schedule', 'scope-success-' || tr,
       '2026-01-05 09:07:45+00'::timestamptz, '{}', 'launched', '', now(), false, 'completed'
FROM unnest(ARRAY['scope-owner', 'scope-foreign']) tr;
`)
	require.NoError(t, err)
	check()
}

// trimEpisode is the ids of a full episode the Inbox reads: all but the
// skipped firings without a chat past the newest window skipped ones.
func trimEpisode(firings []*core.TriggerEventWithRun, window int) []string {
	out := []string{}
	skipped := 0
	for _, f := range firings {
		if f.Event.Outcome == core.TriggerEventSkipped {
			if skipped++; skipped > window && f.Event.ChatID == nil {
				continue
			}
		}
		out = append(out, f.Event.ID)
	}
	return out
}

// noisyEpisodeSeed is two event triggers whose filters declined nearly every
// event: noisy-t0 last succeeded 400 firings ago with a failure since,
// noisy-t1 has never launched. Another 20,000 firings are other triggers'.
const noisyEpisodeSeed = `
INSERT INTO projects (id, name, path, user_id, is_git_repo, created_at, updated_at, last_active, is_forge)
VALUES ('noisy-p', 'p', '/noisy', 'noisy-u', true, now(), now(), now(), false);

INSERT INTO triggers (id, user_id, project_id, name, kind, enabled, workflow, presets, params, message, config, created_at, updated_at, notify_on_complete, acting_identity)
SELECT 'noisy-t' || k, 'noisy-u', 'noisy-p', 'trigger ' || k, 'schedule', true, 'wf', '[]', '{}', '', '{}', now(), now(), false, 'owner'
FROM generate_series(0, 21) k;

INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, payload, outcome, outcome_detail, created_at, capacity_released, run_status)
SELECT 'noisy-e' || k || '-' || n, 'noisy-t' || k, 'noisy-u', 'schedule', 'noisy-' || k || '-' || n,
       now() - n * interval '1 minute', '{}',
       CASE WHEN k = 0 AND n = 20 THEN 'failed' WHEN k = 0 AND n = 400 THEN 'launched' WHEN k > 1 AND n % 4 = 0 THEN 'launched' ELSE 'skipped' END, '',
       now(), false,
       CASE WHEN (k = 0 AND n = 400) OR (k > 1 AND n % 4 = 0) THEN 'completed' END
FROM generate_series(0, 21) k, generate_series(0, 999) n;

ANALYZE projects, triggers, trigger_events;
`

// In prod (2026-12-22) one user's episode reads walked 3,221 firings to use
// 311, twice each. The success and the failures must be read from
// idx_trigger_events_unskipped, and the skipped firings only as far as the
// window and the oldest failure need.
func TestInboxEpisodeReadsDoNotWalkSkippedFirings(t *testing.T) {
	t.Parallel()

	_, raw, cleanup := SetupTestDBWithRawDB(t)
	defer cleanup()
	ctx := context.Background()
	_, err := raw.ExecContext(ctx, noisyEpisodeSeed)
	require.NoError(t, err)

	episodes, failures := store.InboxEpisodeSQL()
	for name, read := range map[string]struct {
		query  string
		window int
	}{"episodes": {episodes, 10}, "failures": {failures, 0}} {
		for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
			t.Run(name+"/"+mode, func(t *testing.T) {
				conn, err := raw.Conn(ctx)
				require.NoError(t, err)
				defer conn.Close()
				_, err = conn.ExecContext(ctx, `SET plan_cache_mode = `+mode)
				require.NoError(t, err)
				stmt := strings.NewReplacer("?0", "$1", "?1", "$2", "?2", "$3", "?3", "$4").Replace(read.query)
				_, err = conn.ExecContext(ctx, `PREPARE inbox_episode(text, text[], integer, integer) AS `+stmt)
				require.NoError(t, err)
				defer func() { _, _ = conn.ExecContext(ctx, `DEALLOCATE inbox_episode`) }()
				plan := explainLines(t, ctx, conn, fmt.Sprintf(
					`EXPLAIN (ANALYZE, COSTS OFF, TIMING OFF, SUMMARY OFF) EXECUTE inbox_episode('noisy-u', ARRAY['noisy-t0', 'noisy-t1'], 500, %d)`, read.window))

				require.NotContains(t, plan, "Seq Scan on trigger_events", "Plan:\n%s", plan)
				require.Equal(t, 2, strings.Count(plan, " idx_trigger_events_unskipped"),
					"the success search and the kept firings must both read the index without skipped firings. Plan:\n%s", plan)
				// noisy-t0's cap search stops at its failure, 21 firings in;
				// each trigger's window is 10 more.
				require.LessOrEqual(t, firingsScanned(t, plan), 21+2*10+5,
					"an episode's skipped firings must not be walked. Plan:\n%s", plan)
			})
		}
	}
}

// firingsScanned is how many rows the plan's trigger_events scans read: each
// scan's rows, and those its filter removed, times its loops.
func firingsScanned(t *testing.T, plan string) int {
	t.Helper()
	total, loops := 0, 0
	inScan := false
	for _, line := range strings.Split(plan, "\n") {
		if strings.Contains(line, "->") {
			inScan = strings.Contains(line, "on trigger_events")
			if at := strings.Index(line, "(actual rows="); inScan && at >= 0 {
				var rows int
				_, err := fmt.Sscanf(line[at:], "(actual rows=%d loops=%d)", &rows, &loops)
				require.NoError(t, err, line)
				total += rows * loops
			}
			continue
		}
		if _, removed, ok := strings.Cut(line, "Rows Removed by Filter: "); ok && inScan {
			var n int
			_, err := fmt.Sscanf(removed, "%d", &n)
			require.NoError(t, err, line)
			total += n * loops
		}
	}
	return total
}
