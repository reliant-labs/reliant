// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// The inbox.sql port (P5b L1b), interleaved with the Repository.
func TestInboxQueries(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	for _, id := range []string{"in-approval", "in-question", "in-machine", "in-archived", "in-done"} {
		if err := store.InsertChat(ctx, env.ORM, convChat(id, at)); err != nil {
			t.Fatalf("InsertChat(%s): %v", id, err)
		}
	}
	mustExecConv(t, env, `INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, created_at)
		VALUES ('ap-1', 'in-approval', 2, 'entity-1', 1, 'deploy?', $1),
		       ('ap-archived', 'in-archived', 2, 'entity-2', 1, 'archived', $1),
		       ('ap-done', 'in-done', 2, 'entity-3', 1, 'done', $1),
		       ('ap-resolved', 'in-approval', 2, 'entity-4', 2, 'resolved', $1)`, at)
	if err := store.InsertQuestion(ctx, env.ORM, &core.Question{ID: "q-1", ChatID: "in-question", WorkflowID: "wf-q", ThreadID: "thread-q",
		Status: core.QuestionStatusPending, Metadata: convStr(`{"questions":[]}`), CreatedAt: at.Add(time.Minute)}); err != nil {
		t.Fatalf("InsertQuestion: %v", err)
	}
	// A blocking item is listed only beside a root run that is neither
	// completed nor cancelled.
	convWorkflow(t, env, "wf-approval", "in-approval", core.WorkflowStateActive, core.StopReasonUnspecified)
	convWorkflow(t, env, "wf-question", "in-question", core.WorkflowStateStopped, core.StopReasonFailed)
	// Waiting for its machine: a live root run behind the daemon-pending
	// marker (display_state 8).
	convWorkflow(t, env, "wf-machine", "in-machine", core.WorkflowStateActive, core.StopReasonUnspecified)
	if _, err := store.SetChatDaemonBlocked(ctx, env.ORM, "in-machine", true); err != nil {
		t.Fatalf("SetChatDaemonBlocked: %v", err)
	}
	// Archived, and a completed run: neither is waiting on anyone.
	if err := rowreads.WithRepo(env.Repo).UpdateChatState(ctx, "in-archived", core.ChatStateArchived, "test"); err != nil {
		t.Fatalf("archive: %v", err)
	}
	convWorkflow(t, env, "wf-done", "in-done", core.WorkflowStateStopped, core.StopReasonCompleted)

	got, err := store.ListInboxPending(ctx, env.ORM, storetest.SeedUserID)
	if err != nil {
		t.Fatalf("ListInboxPending: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("ListInboxPending = %v; want approval, question, waiting machine", convInboxKeys(got))
	}
	kinds := []core.InboxPendingKind{got[0].Kind, got[1].Kind, got[2].Kind}
	if !reflect.DeepEqual(kinds, []core.InboxPendingKind{core.InboxPendingApproval, core.InboxPendingQuestion, core.InboxPendingWaitingForMachine}) ||
		got[0].Text1 != "deploy?" || got[0].Int1 != 2 || got[1].Text1 != "thread-q" || got[2].ChatID != "in-machine" || got[0].ProjectName != "Test Project" {
		t.Fatalf("ListInboxPending = %+v", got)
	}
	if other, err := store.ListInboxPending(ctx, env.ORM, "someone-else"); err != nil || len(other) != 0 {
		t.Fatalf("ListInboxPending(other user) = %+v, %v; want none", other, err)
	}

	// An access request for a connection, raised in the chat of the run that
	// asked, is not a blocking approval of the chat's owner: it is decided by
	// the connection's administrators (their own item), so it is never listed
	// to the person who happens to own the chat.
	mustExecConv(t, env, `INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, metadata, created_at)
		VALUES ('ap-grant', 'in-approval', 3, 'connection_grant_request:r-1', 1, 'access request',
		        '{"kind":"connection_grant_request","request_id":"r-1"}', $1)`, at)
	again, err := store.ListInboxPending(ctx, env.ORM, storetest.SeedUserID)
	if err != nil {
		t.Fatalf("ListInboxPending: %v", err)
	}
	if len(again) != len(got) {
		t.Fatalf("ListInboxPending with an access request card = %v; want the same items as without it (%v)", convInboxKeys(again), convInboxKeys(got))
	}
	for _, p := range again {
		if p.ItemKey == "ap-grant" {
			t.Fatalf("the access request card is listed as the chat owner's approval: %+v", p)
		}
	}

	// Dismissals: written by one layer, read by the other; idempotent; scoped
	// to the user.
	keys := convInboxKeys(got)
	if err := store.DismissInboxItems(ctx, env.ORM, storetest.SeedUserID, []string{keys[0], keys[1]}, at); err != nil {
		t.Fatalf("DismissInboxItems: %v", err)
	}
	if err := store.DismissInboxItems(ctx, env.ORM, storetest.SeedUserID, []string{keys[1], keys[2]}, at.Add(time.Minute)); err != nil {
		t.Fatalf("DismissInboxItems (again): %v", err)
	}
	if err := store.DismissInboxItems(ctx, env.ORM, "someone-else", []string{keys[0]}, at); err != nil {
		t.Fatalf("DismissInboxItems(other user): %v", err)
	}
	if err := store.DismissInboxItems(ctx, env.ORM, storetest.SeedUserID, nil, at); err != nil {
		t.Fatalf("DismissInboxItems(none): %v", err)
	}
	candidates := append([]string{"never-dismissed"}, keys...)
	dismissed, err := store.ListDismissedInboxItemIDs(ctx, env.ORM, storetest.SeedUserID, candidates)
	if err != nil {
		t.Fatalf("ListDismissedInboxItemIDs: %v", err)
	}
	want := map[string]bool{keys[0]: true, keys[1]: true, keys[2]: true}
	if !reflect.DeepEqual(dismissed, want) {
		t.Fatalf("ListDismissedInboxItemIDs = %v, want %v", dismissed, want)
	}
	// The second dismissal of keys[1] kept the first one's time.
	row, err := store.GetInboxDismissalByPK(ctx, env.ORM, storetest.SeedUserID, keys[1])
	if err != nil || !row.DismissedAt.Equal(at) {
		t.Fatalf("GetInboxDismissalByPK = %+v, %v; want dismissed_at %v", row, err, at)
	}

	if err := store.RestoreInboxItems(ctx, env.ORM, storetest.SeedUserID, []string{keys[0], "never-dismissed"}); err != nil {
		t.Fatalf("RestoreInboxItems: %v", err)
	}
	if err := store.RestoreInboxItems(ctx, env.ORM, storetest.SeedUserID, []string{keys[2]}); err != nil {
		t.Fatalf("RestoreInboxItems (again): %v", err)
	}
	dismissed, err = store.ListDismissedInboxItemIDs(ctx, env.ORM, storetest.SeedUserID, keys)
	if err != nil || !reflect.DeepEqual(dismissed, map[string]bool{keys[1]: true}) {
		t.Fatalf("after restore ListDismissedInboxItemIDs = %v, %v; want only %s", dismissed, err, keys[1])
	}
	if other, err := store.ListDismissedInboxItemIDs(ctx, env.ORM, "someone-else", keys); err != nil || !reflect.DeepEqual(other, map[string]bool{keys[0]: true}) {
		t.Fatalf("other user's dismissals = %v, %v; want only %s", other, err, keys[0])
	}
	if none, err := store.ListDismissedInboxItemIDs(ctx, env.ORM, storetest.SeedUserID, nil); err != nil || len(none) != 0 {
		t.Fatalf("ListDismissedInboxItemIDs(no candidates) = %v, %v", none, err)
	}
}

// A question a workflow node posted waits on its owner after its chat is
// archived, whether answering records it or continues the chat; an agent's
// async question in an archived chat does not.
func TestInboxListsArchivedChatNodeQuestions(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 13, 6, 0, 0, 0, time.UTC)
	if err := store.InsertChat(ctx, env.ORM, convChat("arch", at)); err != nil {
		t.Fatalf("InsertChat: %v", err)
	}
	owner := storetest.SeedUserID
	for _, q := range []*core.Question{
		{ID: "node-record", OwnerID: &owner, RecordAnswerOnly: true},
		{ID: "node-continue", OwnerID: &owner},
		{ID: "agent-async"},
	} {
		q.ChatID, q.WorkflowID, q.ThreadID, q.Async = "arch", "arch", "arch", true
		q.Status, q.Metadata, q.CreatedAt = core.QuestionStatusPending, convStr(`{"questions":[]}`), at
		if err := store.InsertQuestion(ctx, env.ORM, q); err != nil {
			t.Fatalf("InsertQuestion(%s): %v", q.ID, err)
		}
	}
	if err := rowreads.WithRepo(env.Repo).UpdateChatState(ctx, "arch", core.ChatStateArchived, "test"); err != nil {
		t.Fatalf("archive: %v", err)
	}

	got, err := store.ListInboxPending(ctx, env.ORM, storetest.SeedUserID)
	if err != nil {
		t.Fatalf("ListInboxPending: %v", err)
	}
	keys := convInboxKeys(got)
	sort.Strings(keys)
	if !reflect.DeepEqual(keys, []string{"node-continue", "node-record"}) {
		t.Fatalf("ListInboxPending = %v; want both node questions and not the agent's", keys)
	}
}

// A personal-funding question is listed to its asker while it is unanswered,
// keyed by the chat and when it asked; an answered one, another person's and
// an archived chat's are not.
func TestInboxListsPersonalFundingQuestion(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 13, 6, 0, 0, 123456000, time.UTC)
	for _, id := range []string{"pf-asked", "pf-answered", "pf-other", "pf-archived"} {
		if err := store.InsertChat(ctx, env.ORM, convChat(id, at)); err != nil {
			t.Fatalf("InsertChat(%s): %v", id, err)
		}
	}
	if err := rowreads.WithRepo(env.Repo).UpdateChatState(ctx, "pf-archived", core.ChatStateArchived, "test"); err != nil {
		t.Fatalf("archive: %v", err)
	}
	put := func(chatID, userID, state string) {
		t.Helper()
		if err := store.PutChatPersonalFunding(ctx, env.ORM, core.PersonalFunding{
			ChatID: chatID, UserID: userID, OrgID: "org-1", State: state, Reason: core.PersonalFundingLimited,
			Model: "claude-opus", AskedAt: at, UpdatedAt: at,
		}); err != nil {
			t.Fatalf("PutChatPersonalFunding(%s): %v", chatID, err)
		}
	}
	put("pf-asked", storetest.SeedUserID, core.PersonalFundingAsked)
	put("pf-answered", storetest.SeedUserID, core.PersonalFundingKeepWaiting)
	put("pf-other", "someone-else", core.PersonalFundingAsked)
	put("pf-archived", storetest.SeedUserID, core.PersonalFundingAsked)

	got, err := store.ListInboxPending(ctx, env.ORM, storetest.SeedUserID)
	if err != nil {
		t.Fatalf("ListInboxPending: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("ListInboxPending = %v; want only pf-asked", convInboxKeys(got))
	}
	p := got[0]
	wantKey := "pf-asked@" + at.Format("20060102T150405.000000")
	if p.Kind != core.InboxPendingPersonalFunding || p.ChatID != "pf-asked" || p.ItemKey != wantKey ||
		p.Text1 != core.PersonalFundingLimited || p.Text2 != "claude-opus" || !p.WaitingSince.Equal(at) {
		t.Fatalf("ListInboxPending[0] = %+v; want the personal funding question keyed %s", p, wantKey)
	}
}

func convInboxKeys(items []*core.InboxPending) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ItemKey
	}
	return out
}

func mustExecConv(t *testing.T, env *storetest.Env, query string, args ...any) {
	t.Helper()
	if _, err := env.SQL.Exec(query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// Every Inbox read and write takes the owner and refuses an empty one: a
// store List with no owner would otherwise answer every user's rows.
func TestInboxStore_EmptyOwnerFailsClosed(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	ids := []string{"approval:a1"}

	if _, err := store.ListInboxPending(ctx, env.ORM, ""); err == nil {
		t.Error("ListInboxPending with no owner must fail")
	}
	if _, err := store.ListDismissedInboxItemIDs(ctx, env.ORM, "", ids); err == nil {
		t.Error("ListDismissedInboxItemIDs with no owner must fail")
	}
	if err := store.DismissInboxItems(ctx, env.ORM, "", ids, time.Now()); err == nil {
		t.Error("DismissInboxItems with no owner must fail")
	}
	if err := store.RestoreInboxItems(ctx, env.ORM, "", ids); err == nil {
		t.Error("RestoreInboxItems with no owner must fail")
	}
	if _, err := store.ListAttentionIncidents(ctx, env.ORM, ""); err == nil {
		t.Error("ListAttentionIncidents with no owner must fail")
	}
	if _, err := store.AttentionManagedChats(ctx, env.ORM, "", []string{"c1"}); err == nil {
		t.Error("AttentionManagedChats with no owner must fail")
	}
	if _, err := store.RecentTriggerOutcomes(ctx, env.ORM, "", []string{"t1"}, 5); err == nil {
		t.Error("RecentTriggerOutcomes with no owner must fail")
	}
	if _, err := store.FiringsSinceLastUnmanagedSuccess(ctx, env.ORM, "", []string{"t1"}, 5); err == nil {
		t.Error("FiringsSinceLastUnmanagedSuccess with no owner must fail")
	}
	if _, err := store.ListNoOrgAccountPauses(ctx, env.ORM, "", nil); err == nil {
		t.Error("ListNoOrgAccountPauses with no owner must fail")
	}
	if _, err := store.ListPersonallyFundedTriggers(ctx, env.ORM, ""); err == nil {
		t.Error("ListPersonallyFundedTriggers with no owner must fail")
	}
}
