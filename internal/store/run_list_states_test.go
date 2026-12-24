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
