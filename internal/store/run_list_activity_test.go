// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// seedMessage writes one message into chat at at, under a thread and context
// window of its own.
func seedMessage(t *testing.T, env *storetest.Env, chat, id string, at time.Time) {
	t.Helper()
	mustExec(t, env, `INSERT INTO threads (id, chat_id, origin, created_at) VALUES ($1 || '-thread', $2, 'root', $3)`, id, chat, at)
	mustExec(t, env, `INSERT INTO context_windows (id, thread_id, sequence, created_at) VALUES ($1 || '-cw', $1 || '-thread', 1, $2)`, id, at)
	mustExec(t, env, `INSERT INTO messages (id, chat_id, ordinal, thread_id, context_window_id, role, created_at, updated_at, seq)
		VALUES ($1, $2, 1, $1 || '-thread', $1 || '-cw', 1, $3, $3, 1)`, id, chat, at)
}

// A run's last activity is when it was last active, not chats.last_active,
// which only a rename or a state change writes: a chat in use for weeks keeps
// the last_active it was created with (prod chat d4b64c90: last_active
// 2026-11-19, newest message 2026-12-23). A message counts, and so does the
// root workflow's last turn; the list orders by the turn.
func TestListRunsLastActivityIsWhenTheRunWasLastActive(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedRuns(t, env, []runSeed{
		{id: "long-lived", status: core.Completed(), at: l2Base},
		{id: "recent-turn", status: core.Completed(), at: l2Base.Add(time.Minute)},
		{id: "quiet", status: core.Completed(), at: l2Base.Add(2 * time.Minute)},
		{id: "running", status: core.Active(), at: l2Base.Add(3 * time.Minute)},
	})
	// As prod writes them: last_active never moved from the chat's creation.
	mustExec(t, env, `UPDATE chats SET last_active = created_at`)
	// long-lived's newest message is minutes old; running's is mid-turn.
	messageAt := time.Now().UTC().Add(-5 * time.Minute).Truncate(time.Microsecond)
	seedMessage(t, env, "long-lived", "long-lived-msg", messageAt)
	runningAt := l2Base.Add(30 * 24 * time.Hour)
	seedMessage(t, env, "running", "running-msg", runningAt)
	// recent-turn's root finished a turn a day after it started.
	turnAt := l2Base.Add(24 * time.Hour)
	mustExec(t, env, `UPDATE workflows SET completed_at = $1 WHERE id = 'recent-turn'`, turnAt)

	got, _, err := store.ListRuns(ctx, env.ORM, core.RunListFilters{UserID: storetest.SeedUserID, Limit: 10, ByLastActive: true})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*core.RunListItem{}
	for _, run := range got {
		byID[run.ChatID] = run
	}
	for id, want := range map[string]time.Time{
		"long-lived":  messageAt,
		"recent-turn": turnAt,
		"quiet":       l2Base.Add(2*time.Minute + time.Minute), // its root completed a minute in
		"running":     runningAt,
	} {
		run := byID[id]
		if run == nil {
			t.Fatalf("%s not listed: %v", id, runIDs(got))
		}
		if !run.LastActivityAt.Equal(want) {
			t.Errorf("%s last activity = %v, want %v (last_active %v)", id, run.LastActivityAt, want, run.LastActive)
		}
	}
	// Ordered by the turn the rows record: recent-turn's day-later
	// completion puts it first. A message is read for the page alone, so it
	// does not order (runPageSQL).
	if ids := runIDs(got); ids[0] != "recent-turn" {
		t.Errorf("by last active = %v, want recent-turn first", ids)
	}
}

// A failed run carries why it failed, as recorded on its root workflow, and
// when it ended, however long before that it started.
func TestListRunsCarriesTheFailure(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedRuns(t, env, []runSeed{
		{id: "failed", status: core.Failed(), at: l2Base},
		{id: "failed-silently", status: core.Failed(), at: l2Base.Add(time.Minute)},
		{id: "done", status: core.Completed(), at: l2Base.Add(2 * time.Minute)},
	})
	endedAt := l2Base.Add(72 * time.Hour)
	mustExec(t, env, `UPDATE workflows SET failure_detail = 'step build: exit status 2', completed_at = $1 WHERE id = 'failed'`, endedAt)

	got, _, err := store.ListRuns(ctx, env.ORM, core.RunListFilters{UserID: storetest.SeedUserID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range got {
		switch run.ChatID {
		case "failed":
			if run.FailureDetail != "step build: exit status 2" {
				t.Errorf("failed run's failure = %q", run.FailureDetail)
			}
			if run.CompletedAt == nil || !run.CompletedAt.Equal(endedAt) {
				t.Errorf("failed run ended %v, want %v", run.CompletedAt, endedAt)
			}
		default:
			if run.FailureDetail != "" {
				t.Errorf("%s carries failure %q, want none", run.ChatID, run.FailureDetail)
			}
		}
	}
}

// The newest message is read for the page's rows only: the list probes
// messages at most once per row it returns, never once per chat the account
// owns (185k on the heaviest).
func TestListRunsReadsMessagesForThePageOnly(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, workflow_id, state, created_at, updated_at, last_active)
		SELECT 'c-' || n, 'run', $1, $2, 'c-' || n, 1, now() - n * interval '1 minute', now(), now() - n * interval '1 minute' FROM generate_series(1, 2000) n`,
		storetest.SeedProjectID, storetest.SeedUserID)
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, completed_at, state, stop_reason)
		SELECT 'c-' || n, 'c-' || n, 'wf', 'c-' || n, now(), now() - n * interval '1 minute', 3, 1 FROM generate_series(1, 2000) n`)
	mustExec(t, env, `ANALYZE chats, workflows, messages`)

	filters := core.RunListFilters{UserID: storetest.SeedUserID, Limit: 20, ByLastActive: true}
	got, _, err := store.ListRuns(ctx, env.ORM, filters)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 20 || got[0].ChatID != "c-1" {
		t.Fatalf("listed %v, want the 20 most recently active from c-1", runIDs(got))
	}
	var lines []string
	if err := env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) ?`, store.ListRunsQuery(env.ORM, filters)).Scan(ctx, &lines); err != nil {
		t.Fatal(err)
	}
	var plan []struct{ Plan planNode }
	if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &plan); err != nil {
		t.Fatal(err)
	}
	probes := plan[0].Plan.loopsOf("messages")
	if probes == 0 || probes > float64(filters.Limit+1) {
		t.Errorf("messages probed %.0f times for a page of %d, want at most %d. Plan:\n%s", probes, filters.Limit, filters.Limit+1, strings.Join(lines, "\n"))
	}
}

// loopsOf is how many times the plan scanned relation.
func (n planNode) loopsOf(relation string) float64 {
	total := 0.0
	if n.Relation == relation {
		total = n.Loops
	}
	for _, child := range n.Plans {
		total += child.loopsOf(relation)
	}
	return total
}
