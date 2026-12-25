// Copyright (c) 2026 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// Both run lists — the run log and the newest run per workflow (the
// Workflows list's "Last run") — honour the same scope: one org (with the
// caller's unassigned runs in their default org), and one project or the
// union of several (the side nav's choice of several projects).
func TestRunListsScopeByOrgAndProjectSet(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC) // fixed: nothing here depends on the wall clock
	user := storetest.SeedUserID

	for _, p := range []*core.Project{
		{ID: "p-acme", OrgID: orgp("acme")},
		{ID: "p-acme2", OrgID: orgp("acme")},
		{ID: "p-home", OrgID: orgp("home")},
	} {
		p.UserID, p.Name, p.Path, p.CreatedAt, p.UpdatedAt, p.LastActive = user, p.ID, "/srv/"+p.ID, at, at, at
		if err := store.InsertProject(ctx, env.Repo.ORM(), p); err != nil {
			t.Fatal(err)
		}
	}
	// c-home is wf's newest run of all, in another org than acme's.
	for i, c := range []struct{ id, project, workflow string }{
		{"c-acme", "p-acme", "wf"},
		{"c-acme2", "p-acme2", "wf2"},
		{"c-legacy", storetest.SeedProjectID, "wf3"},
		{"c-home", "p-home", "wf"},
	} {
		workflow := c.workflow
		created := at.Add(time.Duration(i) * time.Minute)
		chat := &core.Chat{ID: c.id, ProjectID: c.project, UserID: user, Title: c.id, WorkflowName: &workflow,
			CreatedAt: created, UpdatedAt: created, LastActive: created}
		switch c.project {
		case "p-acme", "p-acme2":
			chat.OrgID = orgp("acme")
		case "p-home":
			chat.OrgID = orgp("home")
		}
		if err := store.InsertChat(ctx, env.ORM, chat); err != nil {
			t.Fatal(err)
		}
	}

	lastRuns := func(f core.RunListFilters) map[string]string {
		t.Helper()
		f.UserID = user
		items, err := store.LastRunPerWorkflow(ctx, env.ORM, f)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, it := range items {
			got[it.WorkflowName] = it.ChatID
		}
		return got
	}
	runs := func(f core.RunListFilters) []string {
		t.Helper()
		f.UserID, f.Limit = user, 50
		items, _, err := store.ListRuns(ctx, env.ORM, f)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, it := range items {
			ids = append(ids, it.ChatID)
		}
		return ids
	}
	same := func(name string, got, want any) {
		t.Helper()
		if gotS, wantS := fmt.Sprint(got), fmt.Sprint(want); gotS != wantS {
			t.Fatalf("%s = %s, want %s", name, gotS, wantS)
		}
	}

	same("last runs of acme", lastRuns(core.RunListFilters{Org: &core.OrgScope{OrgID: "acme"}}),
		map[string]string{"wf": "c-acme", "wf2": "c-acme2"})
	same("last runs of home, the default", lastRuns(core.RunListFilters{Org: &core.OrgScope{OrgID: "home", IncludeUnassigned: true}}),
		map[string]string{"wf": "c-home", "wf3": "c-legacy"})
	same("last runs, no org", lastRuns(core.RunListFilters{}),
		map[string]string{"wf": "c-home", "wf2": "c-acme2", "wf3": "c-legacy"})
	same("last runs of two projects", lastRuns(core.RunListFilters{ProjectIDs: []string{"p-acme", "p-acme2"}}),
		map[string]string{"wf": "c-acme", "wf2": "c-acme2"})

	same("runs of two projects", runs(core.RunListFilters{ProjectIDs: []string{"p-acme", "p-home"}}), []string{"c-home", "c-acme"})
	same("runs of project_id with project_ids", runs(core.RunListFilters{ProjectID: orgp("p-acme2"), ProjectIDs: []string{"p-home"}}),
		[]string{"c-home", "c-acme2"})
	same("runs of one project", runs(core.RunListFilters{ProjectIDs: []string{"p-acme"}}), []string{"c-acme"})
	// Orgs: a set of orgs, with or without the runs of none.
	same("runs of a set of orgs", runs(core.RunListFilters{Orgs: &core.ChatOrgs{IDs: []string{"home"}, Unassigned: true}}), []string{"c-home", "c-legacy"})
	same("runs of a set without the unassigned", runs(core.RunListFilters{Orgs: &core.ChatOrgs{IDs: []string{"acme", "home"}}}), []string{"c-home", "c-acme2", "c-acme"})
	same("runs of no org at all", runs(core.RunListFilters{Orgs: &core.ChatOrgs{}}), []string(nil))

	// The log's orgs are its runs' and its triggers', each once, and only the user's.
	for id, org := range map[string]string{"t-acme": "acme", "t-only": "globex"} {
		if err := triggertest.Create(ctx, env.Repo, &core.Trigger{ID: id, UserID: user, ProjectID: "p-acme", Name: id,
			Kind: core.TriggerKindSchedule, Workflow: "wf", Config: []byte(`{"interval":"1h"}`), CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
		if _, err := env.ORM.Bun().NewRaw(`UPDATE triggers SET org_id = ? WHERE id = ?`, org, id).Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	logOrgs := func(userID string, limit int) []string {
		t.Helper()
		orgs, err := store.ListRunLogOrgs(ctx, env.ORM, userID, limit)
		if err != nil {
			t.Fatal(err)
		}
		return orgs
	}
	same("the log's orgs", logOrgs(user, 10), []string{"acme", "globex", "home"})
	same("the log's orgs, two at most", logOrgs(user, 2), []string{"acme", "globex"})
	same("another user's", logOrgs("someone-else", 10), []string(nil))

	same("runs of two projects in acme", runs(core.RunListFilters{Org: &core.OrgScope{OrgID: "acme"}, ProjectIDs: []string{"p-acme", "p-home"}}),
		[]string{"c-acme"})
}

// The orgs of a run log are found by an index lookup for each org, not by
// reading the chats and triggers: one account has 184k chats in prod
// (2026-12-23). So the rows read must not grow with them.
func TestListRunLogOrgsReadsNoMoreForMoreRows(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	user := storetest.SeedUserID
	// Seven in ten chats are in one org, a tenth in another and a fifth in none;
	// triggers are in a third org, and somebody else's in a fourth.
	seed := func(from, to int) {
		mustExec(t, env, `INSERT INTO chats (id, title, project_id, user_id, workflow_id, state, org_id, created_at, updated_at, last_active)
			SELECT 'c-' || n, 'run', $1, $2, 'c-' || n, 3, CASE WHEN n % 10 < 7 THEN 'acme' WHEN n % 10 = 7 THEN 'home' END, now(), now(), now()
			FROM generate_series($3::int, $4::int) n`, storetest.SeedProjectID, user, from, to)
		mustExec(t, env, `INSERT INTO triggers (id, user_id, project_id, name, kind, workflow, org_id)
			SELECT 't-' || n, CASE WHEN n % 5 = 0 THEN 'someone-else' ELSE $2 END, $1, 't-' || n, 'schedule', 'wf', CASE WHEN n % 5 = 0 THEN 'theirs' ELSE 'globex' END
			FROM generate_series($3::int, $4::int) n`, storetest.SeedProjectID, user, from/20+1, to/20)
		mustExec(t, env, `ANALYZE chats, triggers`)
	}
	measure := func(rows int) {
		t.Helper()
		orgs, err := store.ListRunLogOrgs(ctx, env.ORM, user, 101)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprint(orgs); got != "[acme globex home]" {
			t.Fatalf("orgs = %s", got)
		}
		var lines []string
		if err := env.ORM.Bun().NewRaw(`EXPLAIN (ANALYZE, TIMING OFF, FORMAT JSON) `+store.ListRunLogOrgsSQL, user, 101).Scan(ctx, &lines); err != nil {
			t.Fatal(err)
		}
		var plan []struct{ Plan planNode }
		if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &plan); err != nil {
			t.Fatal(err)
		}
		if read := plan[0].Plan.read(); read == 0 || read > 20 {
			t.Errorf("with %d chats: %.0f rows read, want a few for each org. Plan:\n%s", rows, read, strings.Join(lines, "\n"))
		}
	}
	seed(1, 2000)
	measure(2000)
	seed(2001, 10000)
	measure(10000)
}
