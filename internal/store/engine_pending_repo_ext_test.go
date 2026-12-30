package store_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// seedEnginePendingRun writes an Engine run of app in org for end user eu
// (its principal id; "" for none, external id ext) i minutes after
// engineNow, whose root recorded decider (nil: no workflow source), with one
// pending approval and one pending question; and returns the approval's id
// and the question's.
func seedEnginePendingRun(t *testing.T, env *storetest.Env, id, app, org, eu, ext string, i int, decider *string) (string, string) {
	t.Helper()
	ctx := context.Background()
	at := engineNow.Add(time.Duration(i) * time.Minute)
	if eu != "" {
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO engine_end_users (id, org_id, external_id, created_at, updated_at)
			VALUES ($1,$2,$3,$4,$4) ON CONFLICT DO NOTHING`, eu, org, ext, at); err != nil {
			t.Fatalf("seed end user: %v", err)
		}
	}
	var endUser any
	if eu != "" {
		endUser = eu
	}
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, title, project_id, user_id, org_id, end_user_id, created_at, updated_at, last_active)
		VALUES ($1,$1,$2,$3,$4,$5,$6,$6,$6)`, "chat-"+id, storetest.SeedProjectID, app, org, endUser, at); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ($1,$2,'wf',$1,$3,2,0)`, id, "chat-"+id, at); err != nil {
		t.Fatalf("seed workflow: %v", err)
	}
	if decider != nil {
		src, err := json.Marshal(map[string]any{"kind": "none", "root": map[string]string{"ref": "wf"}, "approval_decider": *decider})
		require.NoError(t, err)
		if _, err := env.SQL.ExecContext(ctx, `UPDATE workflows SET workflow_source_json = $2 WHERE id = $1`, id, string(src)); err != nil {
			t.Fatalf("seed source: %v", err)
		}
	}
	require.NoError(t, store.RecordEngineRun(ctx, env.ORM, store.EngineRun{RunID: id, UserID: app, OrgID: org, Workflow: "wf", EndUser: ext, CreatedAt: at}))
	approvalID, questionID := "ap-"+id, "q-"+id
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, created_at, temporal_workflow_id)
		VALUES ($1,$2,2,$1,1,'Refund?',$3,$4)`, approvalID, "chat-"+id, at, id); err != nil {
		t.Fatalf("seed approval: %v", err)
	}
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO questions (id, chat_id, workflow_id, temporal_workflow_id, thread_id, step_id, status, metadata, created_at)
		VALUES ($1,$2,$3,$3,$3,'ask',1,'{"type":"ask_user"}',$4)`, questionID, "chat-"+id, id, at.Add(time.Second)); err != nil {
		t.Fatalf("seed question: %v", err)
	}
	return approvalID, questionID
}

func pendingIDs(items []store.EnginePendingItem) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ID
	}
	return out
}

// What an app's Engine runs wait on: its own in its org, oldest first,
// narrowed to an end user's (by the app's id for them, or pinned to the
// principal a session token is bound to) or one run's; never another app's
// or another org's, never one decided, and never a chat Engine did not start.
func TestListEnginePending_IsolatesAndNarrows(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	apA, qA := seedEnginePendingRun(t, env, "run-a", "app", "org-a", "eu-a", "cust-a", 1, strp(""))
	apB, qB := seedEnginePendingRun(t, env, "run-b", "app", "org-a", "eu-b", "cust-b", 2, strp("org_member"))
	seedEnginePendingRun(t, env, "run-other-app", "other", "org-a", "eu-a", "cust-a", 3, nil)
	seedEnginePendingRun(t, env, "run-other-org", "app", "org-b", "eu-x", "cust-a", 4, nil)
	if _, err := env.SQL.ExecContext(ctx, `UPDATE approvals SET status = 2 WHERE id = 'ap-run-other-app'`); err != nil {
		t.Fatal(err)
	}

	all, more, err := store.ListEnginePending(ctx, env.ORM, store.EnginePendingFilters{UserID: "app", OrgID: "org-a", Limit: 10})
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, []string{apA, qA, apB, qB}, pendingIDs(all))
	require.Equal(t, store.EnginePendingApproval, all[0].Kind)
	require.Equal(t, "run-a", all[0].RunID)
	require.Equal(t, "cust-a", all[0].EndUser)
	require.Equal(t, "Refund?", all[0].Title)
	require.EqualValues(t, 2, all[0].ApprovalType)
	require.Equal(t, store.EnginePendingQuestion, all[1].Kind)
	require.Equal(t, "ask", all[1].StepID)
	require.JSONEq(t, `{"type":"ask_user"}`, *all[1].QuestionMetadata)
	require.Equal(t, "org_member", all[2].ApprovalDecider)

	for name, tc := range map[string]struct {
		f    store.EnginePendingFilters
		want []string
	}{
		"bound to eu-a":          {store.EnginePendingFilters{EndUserID: strp("eu-a")}, []string{apA, qA}},
		"bound to eu-b":          {store.EnginePendingFilters{EndUserID: strp("eu-b")}, []string{apB, qB}},
		"bound, naming another":  {store.EnginePendingFilters{EndUserID: strp("eu-a"), EndUser: strp("cust-b")}, []string{}},
		"end user cust-b":        {store.EnginePendingFilters{EndUser: strp("cust-b")}, []string{apB, qB}},
		"one run":                {store.EnginePendingFilters{RunID: strp("run-b")}, []string{apB, qB}},
		"another org's end user": {store.EnginePendingFilters{EndUserID: strp("eu-x")}, []string{}},
	} {
		f := tc.f
		f.UserID, f.OrgID, f.Limit = "app", "org-a", 10
		got, _, err := store.ListEnginePending(ctx, env.ORM, f)
		require.NoError(t, err, name)
		require.Equal(t, tc.want, pendingIDs(got), name)
	}

	// Keyset paging, oldest first.
	page, more, err := store.ListEnginePending(ctx, env.ORM, store.EnginePendingFilters{UserID: "app", OrgID: "org-a", Limit: 3})
	require.NoError(t, err)
	require.True(t, more)
	require.Equal(t, []string{apA, qA, apB}, pendingIDs(page))
	last := page[len(page)-1]
	rest, more, err := store.ListEnginePending(ctx, env.ORM, store.EnginePendingFilters{UserID: "app", OrgID: "org-a", Limit: 3,
		After: &store.EnginePendingCursor{CreatedAt: last.CreatedAt, ID: last.ID}})
	require.NoError(t, err)
	require.False(t, more)
	require.Equal(t, []string{qB}, pendingIDs(rest))
}

// A run's approval decider is what its root recorded, read from any
// workflow of the run, or from the chat's root runs when no id is one.
func TestRunApprovalDeciders(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedEnginePendingRun(t, env, "run-m", "app", "org-a", "", "", 1, strp("org_member"))
	seedEnginePendingRun(t, env, "run-none", "app", "org-a", "", "", 2, nil)
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, chat_id, parent_id, workflow_name, thread, created_at, state, stop_reason)
		VALUES ('child-m', 'chat-run-m', 'run-m', 'sub', 'child-m', $1, 2, 0)`, engineNow); err != nil {
		t.Fatal(err)
	}

	got, unknown, err := store.RunApprovalDeciders(ctx, env.ORM, []string{"child-m"}, "")
	require.NoError(t, err)
	require.Equal(t, []string{"org_member"}, got, "a child reads its root's")
	require.Zero(t, unknown)

	got, unknown, err = store.RunApprovalDeciders(ctx, env.ORM, []string{"no-such", "run-m"}, "chat-run-none")
	require.NoError(t, err)
	require.Equal(t, []string{"org_member"}, got, "the ids win over the chat")
	require.Zero(t, unknown)

	got, unknown, err = store.RunApprovalDeciders(ctx, env.ORM, []string{"no-such"}, "chat-run-none")
	require.NoError(t, err)
	require.Empty(t, got)
	require.Equal(t, 1, unknown, "the chat's root recorded no source")

	got, unknown, err = store.RunApprovalDeciders(ctx, env.ORM, nil, "chat-run-m")
	require.NoError(t, err)
	require.Equal(t, []string{"org_member"}, got)
	require.Zero(t, unknown)

	got, unknown, err = store.RunApprovalDeciders(ctx, env.ORM, []string{"no-such"}, "")
	require.NoError(t, err)
	require.Empty(t, got)
	require.Zero(t, unknown)
}

// An end-user session's run list is pinned to the principal it is bound to
// (workflows.end_user_id, inherited from the chat).
func TestListEngineRuns_EndUserPrincipal(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	seedEnginePendingRun(t, env, "run-a", "app", "org-a", "eu-a", "cust-a", 1, nil)
	seedEnginePendingRun(t, env, "run-b", "app", "org-a", "eu-b", "cust-b", 2, nil)
	seedEnginePendingRun(t, env, "run-app", "app", "org-a", "", "", 3, nil)

	got, _, err := store.ListEngineRuns(ctx, env.ORM, store.EngineRunFilters{UserID: "app", OrgID: "org-a", EndUserID: strp("eu-a"), Limit: 10})
	require.NoError(t, err)
	require.Equal(t, []string{"run-a"}, engineRunIDs(got))
	require.Equal(t, "eu-a", got[0].EndUserID)

	view, found, err := store.GetEngineRun(ctx, env.ORM, "run-app")
	require.NoError(t, err)
	require.True(t, found)
	require.Empty(t, view.EndUserID)
}

// Deleting an end user deletes their row and nothing else: the app's reads
// still name them by the app's id, and their runs and pending items stay
// theirs by Reliant's id. A new end user with the same external id has a new
// id, so a session bound to it reaches none of them.
func TestEngineReadsAfterAnEndUserIsDeleted(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	apA, qA := seedEnginePendingRun(t, env, "run-a", "app", "org-a", "eu-a", "cust-a", 1, strp(""))

	res, err := env.SQL.ExecContext(ctx, `DELETE FROM engine_end_users WHERE id = 'eu-a'`)
	require.NoError(t, err)
	deleted, err := res.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO engine_end_users (id, org_id, external_id, created_at, updated_at)
		VALUES ('eu-a2','org-a','cust-a',$1,$1)`, engineNow); err != nil {
		t.Fatalf("seed the next end user: %v", err)
	}

	view, found, err := store.GetEngineRun(ctx, env.ORM, "run-a")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "cust-a", view.EndUser)
	require.Equal(t, "eu-a", view.EndUserID)

	for name, tc := range map[string]struct {
		endUser, endUserID *string
		runs, pending      []string
	}{
		"the app's id":               {endUser: strp("cust-a"), runs: []string{"run-a"}, pending: []string{apA, qA}},
		"the deleted id":             {endUserID: strp("eu-a"), runs: []string{"run-a"}, pending: []string{apA, qA}},
		"the next end user's own id": {endUserID: strp("eu-a2"), runs: []string{}, pending: []string{}},
	} {
		runs, _, err := store.ListEngineRuns(ctx, env.ORM, store.EngineRunFilters{UserID: "app", OrgID: "org-a", EndUser: tc.endUser, EndUserID: tc.endUserID, Limit: 10})
		require.NoError(t, err, name)
		require.Equal(t, tc.runs, engineRunIDs(runs), name)
		items, _, err := store.ListEnginePending(ctx, env.ORM, store.EnginePendingFilters{UserID: "app", OrgID: "org-a", EndUser: tc.endUser, EndUserID: tc.endUserID, Limit: 10})
		require.NoError(t, err, name)
		require.Equal(t, tc.pending, pendingIDs(items), name)
		for _, it := range items {
			require.Equal(t, "cust-a", it.EndUser, name)
		}
	}
}
