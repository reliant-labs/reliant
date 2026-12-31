// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

var everyRunDisplayState = []core.RunDisplayState{
	core.RunDisplayQueued, core.RunDisplayRunning, core.RunDisplayNeedsInput, core.RunDisplayPaused,
	core.RunDisplayCompleted, core.RunDisplayFailed, core.RunDisplayCancelled, core.RunDisplayWaitingForMachine,
}

// A state filter lists exactly the runs whose own row carries one of the
// states, for every combination of states, whole and a page at a time. The
// narrowing it is planned from (runStateChatsSQL) must never show: a run with
// no root workflow row is queued though no workflow finds it, and a chat with a
// workflow in a state its root is not in is not a run in that state.
func TestListRunsStateFilterListsWhatTheRowsSay(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	statuses := map[string]core.WorkflowStatus{
		"pending": core.Pending(), "active": core.Active(), "paused": core.Paused(),
		"completed": core.Completed(), "failed": core.Failed(), "cancelled": core.Cancelled(),
	}
	names := []string{"pending", "active", "paused", "completed", "failed", "cancelled"}
	var seeds []runSeed
	for _, root := range names {
		seeds = append(seeds, runSeed{id: root, status: statuses[root]})
		for _, thread := range names {
			seeds = append(seeds, runSeed{id: root + "-with-" + thread, status: statuses[root]})
		}
	}
	tied := l2Base.Add(24 * time.Hour)
	seeds = append(seeds,
		runSeed{id: "no-root", noRoot: true},
		runSeed{id: "no-root-archived", noRoot: true, archived: true},
		runSeed{id: "no-root-theirs", noRoot: true, user: "someone-else"},
		runSeed{id: "failed-theirs", status: core.Failed(), user: "someone-else"},
		runSeed{id: "failed-archived", status: core.Failed(), archived: true},
		runSeed{id: "needs-input", status: core.Active()},
		runSeed{id: "waits-for-machine", status: core.Active()},
		runSeed{id: "tie-no-root", noRoot: true, at: tied},
		runSeed{id: "tie-active", status: core.Active(), at: tied},
		runSeed{id: "tie-paused", status: core.Paused(), at: tied},
	)
	seedRuns(t, env, seeds)
	for _, root := range names {
		for _, thread := range names {
			chat := root + "-with-" + thread
			if err := store.InsertWorkflowIfAbsent(ctx, env.ORM, newWorkflow(chat+"-thread", chat, ptr(chat), statuses[thread], l2Base.Add(time.Hour))); err != nil {
				t.Fatal(err)
			}
		}
	}
	mustExec(t, env, `INSERT INTO questions (id, chat_id, workflow_id) VALUES ('q', 'needs-input', 'needs-input')`)
	mustExec(t, env, `UPDATE chats SET daemon_blocked_at = now() WHERE id = 'waits-for-machine'`)

	every := core.RunListFilters{UserID: storetest.SeedUserID, Limit: 200, IncludeArchived: true}
	all, _, err := store.ListRuns(ctx, env.ORM, every)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[core.RunDisplayState]int{}
	for _, run := range all {
		seen[run.DisplayState]++
	}
	for _, st := range everyRunDisplayState {
		if seen[st] == 0 {
			t.Fatalf("no run is in state %d, so nothing below covers it: %v", st, seen)
		}
	}

	for mask := 1; mask < 1<<len(everyRunDisplayState); mask++ {
		var states []core.RunDisplayState
		for i, st := range everyRunDisplayState {
			if mask&(1<<i) != 0 {
				states = append(states, st)
			}
		}
		var want []*core.RunListItem
		for _, run := range all {
			if slices.Contains(states, run.DisplayState) {
				want = append(want, run)
			}
		}
		filters := every
		filters.DisplayStates = states
		got, more, err := store.ListRuns(ctx, env.ORM, filters)
		if err != nil {
			t.Fatalf("%v: %v", states, err)
		}
		if more {
			t.Fatalf("%v: hasMore with every run in the page", states)
		}
		requireSame(t, fmt.Sprintf("states %v", states), got, want)
	}

	// What the Runs page offers, a page at a time: the pages are the whole list.
	for name, states := range map[string][]core.RunDisplayState{
		"live":      {core.RunDisplayQueued, core.RunDisplayRunning, core.RunDisplayPaused, core.RunDisplayWaitingForMachine},
		"needs you": {core.RunDisplayNeedsInput, core.RunDisplayWaitingForMachine},
		"failed":    {core.RunDisplayFailed},
		"cancelled": {core.RunDisplayCancelled},
		"completed": {core.RunDisplayCompleted},
	} {
		filters := every
		filters.DisplayStates = states
		whole, _, err := store.ListRuns(ctx, env.ORM, filters)
		if err != nil {
			t.Fatal(err)
		}
		filters.Limit = 2
		var paged []string
		for {
			page, more, err := store.ListRuns(ctx, env.ORM, filters)
			if err != nil {
				t.Fatal(err)
			}
			paged = append(paged, runIDs(page)...)
			if !more {
				break
			}
			last := page[len(page)-1]
			filters.After = &core.RunCursor{CreatedAt: last.CreatedAt, ChatID: last.ChatID}
		}
		if !slices.Equal(paged, runIDs(whole)) {
			t.Errorf("%s paged two at a time = %v, want %v", name, paged, runIDs(whole))
		}
		if name == "live" && !slices.Contains(paged, "no-root") {
			t.Errorf("live = %v, want the run with no root workflow row in it", paged)
		}
	}
}

// planNode is a node of EXPLAIN (ANALYZE, FORMAT JSON).
type planNode struct {
	Relation string     `json:"Relation Name"`
	Rows     float64    `json:"Actual Rows"`
	Loops    float64    `json:"Actual Loops"`
	Removed  float64    `json:"Rows Removed by Filter"`
	Plans    []planNode `json:"Plans"`
}

// read is how many rows the plan read from tables.
func (n planNode) read() float64 {
	total := 0.0
	if n.Relation != "" {
		total = (n.Rows + n.Removed) * n.Loops
	}
	for _, child := range n.Plans {
		total += child.read()
	}
	return total
}

// The Runs page filtered to states few runs are in reads those runs, not the
// account's history. Filtered by display_state alone it walked every chat the
// account owns looking for a full page: 184k in prod, past the web client's 10s
// (2026-12-23). So the rows read must not grow with the runs that ended.
func TestListRunsStateFilterReadsOnlyRunsInThoseStates(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	finished := func(from, to int) {
		mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, workflow_id, state, created_at, updated_at, last_active)
			SELECT 'ended-' || n, 'run', $1, $2, 'ended-' || n, 3, now() - n * interval '1 minute', now(), now() FROM generate_series($3::int, $4::int) n`,
			storetest.SeedProjectID, storetest.SeedUserID, from, to)
		mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, completed_at, state, stop_reason)
			SELECT 'ended-' || n, 'ended-' || n, 'wf', 'ended-' || n, now(), now(), 3, 1 FROM generate_series($1::int, $2::int) n`, from, to)
		mustExec(t, env, `ANALYZE chats, workflows, trigger_events`)
	}
	seedRuns(t, env, []runSeed{
		{id: "queued", status: core.Pending()}, {id: "no-root", noRoot: true}, {id: "running", status: core.Active()},
		{id: "paused", status: core.Paused()}, {id: "failed", status: core.Failed()}, {id: "cancelled", status: core.Cancelled()},
	})

	filters := map[string]struct {
		states []core.RunDisplayState
		want   string
	}{
		"live":      {[]core.RunDisplayState{core.RunDisplayQueued, core.RunDisplayRunning, core.RunDisplayPaused, core.RunDisplayWaitingForMachine}, "[paused running no-root queued]"},
		"queued":    {[]core.RunDisplayState{core.RunDisplayQueued}, "[no-root queued]"},
		"paused":    {[]core.RunDisplayState{core.RunDisplayPaused}, "[paused]"},
		"failed":    {[]core.RunDisplayState{core.RunDisplayFailed}, "[failed]"},
		"cancelled": {[]core.RunDisplayState{core.RunDisplayCancelled}, "[cancelled]"},
	}
	const most = 100 // a handful for each of at most four runs
	measure := func(ended int) {
		for name, f := range filters {
			list := core.RunListFilters{UserID: storetest.SeedUserID, Limit: 50, IncludeArchived: true, DisplayStates: f.states}
			got, _, err := store.ListRuns(ctx, env.ORM, list)
			if err != nil {
				t.Fatal(err)
			}
			if ids := fmt.Sprint(runIDs(got)); ids != f.want {
				t.Fatalf("%s = %s, want %s", name, ids, f.want)
			}
			var lines []string
			if err := env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) ?`, store.ListRunsQuery(env.ORM, list)).Scan(ctx, &lines); err != nil {
				t.Fatal(err)
			}
			var plan []struct{ Plan planNode }
			if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &plan); err != nil {
				t.Fatal(err)
			}
			read := plan[0].Plan.read()
			t.Logf("%s with %d ended runs: %.0f rows read", name, ended, read)
			if read == 0 || read > most {
				t.Errorf("%s with %d ended runs read %.0f rows, want at most %d. Plan:\n%s", name, ended, read, most, strings.Join(lines, "\n"))
			}
		}
	}
	finished(1, 3000)
	measure(3000)
	finished(3001, 9000)
	measure(9000)
}

// The runs of one automation, and the runs that are not archived, are read
// without the account's other runs: list_runs asks for both, most recently
// active first, so no page limit ends the walk early.
func TestListRunsReadsOnlyTheRunsItsFiltersName(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow)
		SELECT 'trg-' || n, $1, $2, 'trg-' || n, 'schedule', 'wf' FROM generate_series(0, 1) n`, storetest.SeedUserID, storetest.SeedProjectID)
	// Every 1000th run is trg-1's, and every 1000th from 500 on is not archived.
	mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, workflow_id, state, created_at, updated_at, last_active)
		SELECT 'c-' || n, 'run', $1, $2, 'c-' || n, CASE WHEN n % 1000 = 500 THEN 2 ELSE 3 END,
			now() - n * interval '1 minute', now(), now() - n * interval '1 minute' FROM generate_series(1, 6000) n`,
		storetest.SeedProjectID, storetest.SeedUserID)
	mustExec(t, env, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, completed_at, state, stop_reason)
		SELECT 'c-' || n, 'c-' || n, CASE WHEN n % 1000 = 250 THEN 'rare' ELSE 'wf' END, 'c-' || n, now(), now() - n * interval '1 minute', 3, 1 FROM generate_series(1, 6000) n`)
	mustExec(t, env, `INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, outcome, chat_id)
		SELECT 'e-' || n, CASE WHEN n % 1000 = 0 THEN 'trg-1' ELSE 'trg-0' END, $1, 'schedule', 'd-' || n,
			now() - n * interval '1 minute', 'launched', 'c-' || n FROM generate_series(1, 6000) n`, storetest.SeedUserID)
	mustExec(t, env, `ANALYZE chats, workflows, trigger_events, triggers`)

	const most = 200 // a handful for each of six runs
	// No index leads with a workflow's name, so finding its runs reads each chat
	// and its root workflow once; what the view computes per run is read for the
	// workflow's runs alone.
	const once = 2*6000 + most
	// A busy workflow or automation costs no more: the view reads its newest
	// store.ArchivedRunsSearched runs, not all 6,000.
	const busy = 20 * store.ArchivedRunsSearched
	newest := make([]string, 20)
	for i := range newest {
		newest[i] = fmt.Sprintf("c-%d", i+1)
	}
	for name, c := range map[string]struct {
		filters core.RunListFilters
		want    string
		most    float64
	}{
		"one workflow's, archived ones too": {core.RunListFilters{Workflows: []string{"rare"}, IncludeArchived: true},
			"[c-250 c-1250 c-2250 c-3250 c-4250 c-5250]", once},
		"a busy workflow's, archived ones too":   {core.RunListFilters{Workflows: []string{"wf"}, IncludeArchived: true}, fmt.Sprint(newest), once + busy},
		"a busy automation's, archived ones too": {core.RunListFilters{TriggerID: ptr("trg-0"), IncludeArchived: true}, fmt.Sprint(newest), busy},
		"one automation's": {core.RunListFilters{TriggerID: ptr("trg-1"), IncludeArchived: true, DisplayStates: []core.RunDisplayState{core.RunDisplayCompleted}},
			"[c-1000 c-2000 c-3000 c-4000 c-5000 c-6000]", most},
		"not archived": {core.RunListFilters{}, "[c-500 c-1500 c-2500 c-3500 c-4500 c-5500]", most},
	} {
		c.filters.UserID, c.filters.Limit, c.filters.ByLastActive = storetest.SeedUserID, 20, true
		got, _, err := store.ListRuns(ctx, env.ORM, c.filters)
		if err != nil {
			t.Fatal(err)
		}
		if ids := fmt.Sprint(runIDs(got)); ids != c.want {
			t.Errorf("%s runs = %s, want %s", name, ids, c.want)
		}
		var lines []string
		if err := env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) ?`, store.ListRunsQuery(env.ORM, c.filters)).Scan(ctx, &lines); err != nil {
			t.Fatal(err)
		}
		var plan []struct{ Plan planNode }
		if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &plan); err != nil {
			t.Fatal(err)
		}
		read := plan[0].Plan.read()
		t.Logf("%s runs: %.0f rows read", name, read)
		if read == 0 || read > c.most {
			t.Errorf("%s runs read %.0f rows, want at most %.0f. Plan:\n%s", name, read, c.most, strings.Join(lines, "\n"))
		}
	}
}

// The trigger and archived filters list exactly the runs whose own row carries
// the trigger and the state, in the same order: what the plan starts from
// (runTriggerChatsSQL, the live chats index) must never show.
func TestListRunsTriggerAndArchivedFiltersListWhatTheRowsSay(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	mustExec(t, env, `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow)
		SELECT id, $1, $2, id, 'schedule', 'wf' FROM unnest(ARRAY['trg-a', 'trg-b', 'trg-skips', 'trg-none']) id`,
		storetest.SeedUserID, storetest.SeedProjectID)
	seedRuns(t, env, []runSeed{
		{id: "a-done", status: core.Completed()}, {id: "a-archived", status: core.Completed(), archived: true},
		{id: "a-failed", status: core.Failed()}, {id: "a-failed-archived", status: core.Failed(), archived: true},
		{id: "a-running", status: core.Active()}, {id: "a-no-root", noRoot: true},
		{id: "b-done", status: core.Completed()}, {id: "b-archived", status: core.Completed(), archived: true},
		{id: "a-then-b", status: core.Completed()}, {id: "theirs", status: core.Completed(), user: "someone-else"},
		{id: "typed", status: core.Completed()}, {id: "typed-archived", status: core.Completed(), archived: true},
	})
	event := func(id, trigger, user string, chat any, outcome string, after time.Duration) {
		mustExec(t, env, `INSERT INTO trigger_events (id, trigger_id, user_id, kind, dedupe_key, occurred_at, created_at, outcome, chat_id)
			VALUES ($1, $2, $3, 'schedule', $1, $4, $4, $5, $6)`, id, trigger, user, l2Base.Add(after), outcome, chat)
	}
	for _, id := range []string{"a-done", "a-archived", "a-failed", "a-failed-archived", "a-running", "a-no-root", "a-then-b"} {
		event("e-"+id, "trg-a", storetest.SeedUserID, id, "launched", 0)
	}
	event("e-b-done", "trg-b", storetest.SeedUserID, "b-done", "launched", 0)
	event("e-b-archived", "trg-b", storetest.SeedUserID, "b-archived", "launched", 0)
	// A run is its first event's, whichever trigger names it later.
	event("e-a-then-b-2", "trg-b", storetest.SeedUserID, "a-then-b", "launched", time.Hour)
	event("e-theirs", "trg-a", "someone-else", "theirs", "launched", 0)
	event("e-skipped", "trg-skips", storetest.SeedUserID, nil, "skipped", 0)

	states := map[string][]core.RunDisplayState{
		"any": nil, "completed": {core.RunDisplayCompleted}, "failed": {core.RunDisplayFailed},
		"live": {core.RunDisplayQueued, core.RunDisplayRunning, core.RunDisplayNeedsInput, core.RunDisplayWaitingForMachine},
	}
	sizes := map[string]int{}
	for _, byLastActive := range []bool{false, true} {
		all, _, err := store.ListRuns(ctx, env.ORM, core.RunListFilters{UserID: storetest.SeedUserID, Limit: 50, IncludeArchived: true, ByLastActive: byLastActive})
		if err != nil {
			t.Fatal(err)
		}
		if len(all) != 11 {
			t.Fatalf("unfiltered = %v, want the owner's 11 runs", runIDs(all))
		}
		for _, trigger := range []string{"", "trg-a", "trg-b", "trg-skips", "trg-none", "trg-unknown"} {
			for _, archived := range []bool{false, true} {
				for name, displayed := range states {
					filters := core.RunListFilters{UserID: storetest.SeedUserID, Limit: 50, IncludeArchived: archived, ByLastActive: byLastActive, DisplayStates: displayed}
					if trigger != "" {
						filters.TriggerID = ptr(trigger)
					}
					want := []string{}
					for _, run := range all {
						if (trigger == "" || run.TriggerID == trigger) && (archived || !run.Archived) &&
							(displayed == nil || slices.Contains(displayed, run.DisplayState)) {
							want = append(want, run.ChatID)
						}
					}
					got, _, err := store.ListRuns(ctx, env.ORM, filters)
					if err != nil {
						t.Fatal(err)
					}
					if !slices.Equal(runIDs(got), want) {
						t.Errorf("trigger %q, archived %t, %s, by last active %t = %v, want %v", trigger, archived, name, byLastActive, runIDs(got), want)
					}
					if name == "any" && byLastActive {
						sizes[fmt.Sprintf("%s/%t", trigger, archived)] = len(got)
					}
				}
			}
		}
	}
	want := map[string]int{"/false": 7, "/true": 11, "trg-a/false": 5, "trg-a/true": 7, "trg-b/false": 1, "trg-b/true": 2,
		"trg-skips/false": 0, "trg-skips/true": 0, "trg-none/false": 0, "trg-none/true": 0, "trg-unknown/false": 0, "trg-unknown/true": 0}
	if fmt.Sprint(sizes) != fmt.Sprint(want) {
		t.Errorf("runs listed per trigger = %v, want %v", sizes, want)
	}
}
