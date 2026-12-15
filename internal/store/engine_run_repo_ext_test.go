package store_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// engineNow is the fixtures' timestamp: data, not a clock.
var engineNow = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// seedEngineRun writes a chat, its root run in (state, stop) and the run's
// engine_runs record, created i minutes after engineNow.
func seedEngineRun(t *testing.T, env *storetest.Env, id, user, org string, i, state, stop int, endUser string, meta map[string]string) {
	t.Helper()
	ctx := context.Background()
	at := engineNow.Add(time.Duration(i) * time.Minute)
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ($1,$1,$2,$3,$4,$4,$4)`, "chat-"+id, storetest.SeedProjectID, storetest.SeedUserID, at); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ($1,$2,'wf',$1,$3,$4,$5)`, id, "chat-"+id, at, state, stop); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}
	require.NoError(t, store.RecordEngineRun(ctx, env.ORM, store.EngineRun{
		RunID: id, UserID: user, OrgID: org, Workflow: "wf", EndUser: endUser, Metadata: meta, CreatedAt: at,
	}))
}

func engineRunIDs(runs []store.EngineRunView) []string {
	out := make([]string, len(runs))
	for i, r := range runs {
		out[i] = r.RunID
	}
	return out
}

// An app lists only its own runs in its own org: another app's, and its own
// in another org, never appear.
func TestListEngineRuns_IsolatesAppsAndOrgs(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedEngineRun(t, env, "a1", "app-a", "org-a", 1, 2, 0, "u1", map[string]string{"t": "1"})
	seedEngineRun(t, env, "a2", "app-a", "org-a", 2, 3, 1, "u2", map[string]string{"t": "2", "x": "y"})
	seedEngineRun(t, env, "b1", "app-b", "org-b", 3, 2, 0, "u1", nil)
	seedEngineRun(t, env, "a-other-org", "app-a", "org-b", 4, 2, 0, "u1", nil)

	all, more, err := store.ListEngineRuns(ctx, env.ORM, store.EngineRunFilters{UserID: "app-a", OrgID: "org-a", Limit: 10})
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, []string{"a2", "a1"}, engineRunIDs(all), "newest first, the app's own in its org")
	require.Equal(t, store.EngineRunCompleted, all[0].Status)
	require.Equal(t, map[string]string{"t": "2", "x": "y"}, all[0].Metadata)

	b, _, err := store.ListEngineRuns(ctx, env.ORM, store.EngineRunFilters{UserID: "app-b", OrgID: "org-b", Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"b1"}, engineRunIDs(b))

	u1 := "u1"
	for name, tc := range map[string]struct {
		f    store.EngineRunFilters
		want []string
	}{
		"end user": {store.EngineRunFilters{EndUser: &u1}, []string{"a1"}},
		"metadata": {store.EngineRunFilters{Metadata: map[string]string{"x": "y"}}, []string{"a2"}},
		"status":   {store.EngineRunFilters{Statuses: []store.EngineRunStatus{store.EngineRunRunning}}, []string{"a1"}},
		"workflow": {store.EngineRunFilters{Workflows: []string{"other"}}, []string{}},
	} {
		f := tc.f
		f.UserID, f.OrgID, f.Limit = "app-a", "org-a", 10
		got, _, err := store.ListEngineRuns(ctx, env.ORM, f)
		require.NoErrorf(t, err, "%s", name)
		require.Equalf(t, tc.want, engineRunIDs(got), "%s", name)
	}

	v, found, err := store.GetEngineRun(ctx, env.ORM, "b1")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "org-b", v.OrgID)
	_, found, err = store.GetEngineRun(ctx, env.ORM, "not-engine")
	require.NoError(t, err)
	require.False(t, found)

	// A second record of a run keeps the first.
	require.NoError(t, store.RecordEngineRun(ctx, env.ORM, store.EngineRun{RunID: "a1", UserID: "app-a", OrgID: "org-a", Workflow: "wf", EndUser: "changed"}))
	v, _, err = store.GetEngineRun(ctx, env.ORM, "a1")
	require.NoError(t, err)
	require.Equal(t, "u1", v.EndUser)
}

func TestListEngineRuns_PagesByKeyset(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	for i := range 5 {
		seedEngineRun(t, env, fmt.Sprintf("p%d", i), "app", "org", i, 2, 0, "", nil)
	}
	var got []string
	var after *store.EngineRunCursor
	for {
		page, more, err := store.ListEngineRuns(ctx, env.ORM, store.EngineRunFilters{UserID: "app", OrgID: "org", Limit: 2, After: after})
		require.NoError(t, err)
		got = append(got, engineRunIDs(page)...)
		if !more {
			break
		}
		last := page[len(page)-1]
		after = &store.EngineRunCursor{CreatedAt: last.CreatedAt, RunID: last.RunID}
	}
	require.Equal(t, []string{"p4", "p3", "p2", "p1", "p0"}, got)
}

// The SQL of each status selects exactly the runs EngineRunStatusOf gives it.
func TestEngineRunStatusSQLMatches(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	want := map[store.EngineRunStatus][]string{}
	i := 0
	for state := 1; state <= 3; state++ {
		for stop := 0; stop <= 4; stop++ {
			id := fmt.Sprintf("s%d-%d", state, stop)
			seedEngineRun(t, env, id, "app", "org", i, state, stop, "", nil)
			i++
			st := store.EngineRunStatusOf(state, stop)
			want[st] = append([]string{id}, want[st]...) // newest first
		}
	}
	for _, st := range []store.EngineRunStatus{store.EngineRunPending, store.EngineRunRunning, store.EngineRunPaused,
		store.EngineRunCompleted, store.EngineRunFailed, store.EngineRunCanceled} {
		got, _, err := store.ListEngineRuns(ctx, env.ORM, store.EngineRunFilters{UserID: "app", OrgID: "org", Limit: 100, Statuses: []store.EngineRunStatus{st}})
		require.NoError(t, err)
		require.Equalf(t, want[st], engineRunIDs(got), "status %s", st)
		for _, r := range got {
			require.Equal(t, st, r.Status)
		}
	}
}
