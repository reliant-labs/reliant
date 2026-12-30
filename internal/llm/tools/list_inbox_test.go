// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/store"
)

// inboxMembers is an authz.Membership over "user/org" keys that also names
// each user's default org, as the orgs resolver does.
type inboxMembers struct {
	member map[string]bool
	def    string
}

func (m inboxMembers) IsMember(_ context.Context, userID, orgID string) (bool, bool, error) {
	return m.member[userID+"/"+orgID], true, nil
}

func (m inboxMembers) DefaultOrg(context.Context, string) (string, error) { return m.def, nil }

// inboxRC is callerRC with the membership an unattended run's activity
// context carries (the worker wires one: providers_worker.go).
func inboxRC(callerID string, m authz.Membership) *rctx.ToolContext {
	rc := callerRC(callerID, "tc-inbox")
	rc.Context = authz.WithMembership(rc.Context, m)
	return rc
}

func execSQL(t *testing.T, repo *db.TestDB, query string, args ...any) {
	t.Helper()
	_, err := repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
	require.NoError(t, err, query)
}

func askUserMetadata(t *testing.T, task bool, questions ...map[string]any) *string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "ask_user", "task": task, "questions": questions})
	require.NoError(t, err)
	s := string(raw)
	return &s
}

func seedQuestion(t *testing.T, repo *db.TestDB, id, chatID string, at time.Time, async bool, metadata *string) {
	t.Helper()
	require.NoError(t, store.InsertQuestion(context.Background(), repo.ORM(), &core.Question{
		ID: id, ChatID: chatID, WorkflowID: chatID, ThreadID: chatID, Status: core.QuestionStatusPending,
		Metadata: metadata, CreatedAt: at, Async: async,
	}))
}

func listInbox(t *testing.T, repo *db.TestDB, rc *rctx.ToolContext, params ListInboxParams) (ToolResponse, ListInboxResponseMetadata) {
	t.Helper()
	resp := callRunTool(t, NewListInboxTool(WithChats(repo), nil), rc, ListInboxToolName, params)
	require.False(t, resp.IsError, resp.Content)
	var meta ListInboxResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	return resp, meta
}

func inboxItemIDs(meta ListInboxResponseMetadata) []string {
	ids := make([]string, len(meta.Items))
	for i, it := range meta.Items {
		ids[i] = it.ItemID
	}
	return ids
}

// list_inbox lists what the person's own Inbox lists of what waits on them:
// another chat's question and approval, newest first, with the question's
// options, recommendation and task parsed; never one they answered,
// dismissed or archived, someone else's, or another org's.
func TestListInbox_ListsWhatTheOwnersInboxLists(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	members := inboxMembers{member: map[string]bool{runTestUser + "/home": true, runTestUser + "/acme": true}, def: "home"}
	callerID := newCaller(t, repo)

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	chat := func(user string) string {
		id := uuid.NewString()
		seedRun(t, repo, runSeed{id: id, user: user, title: "chat " + id[:8], status: db.Active()})
		return id
	}
	asker, tasker, answered, dismissed, archived, acme, theirs := chat(runTestUser), chat(runTestUser), chat(runTestUser),
		chat(runTestUser), chat(runTestUser), chat(runTestUser), chat("someone-else")

	long := strings.Repeat("é", 700) + ` Answer "yes" or "no".` // two bytes a character: a byte cut would split one
	seedQuestion(t, repo, "q-ask", asker, base, false, askUserMetadata(t, false,
		map[string]any{"question": long, "options": []map[string]any{{"label": "Wait"}, {"label": "Ship it (Recommended)"}}},
		map[string]any{"question": "second", "options": []map[string]any{{"label": "x"}}}))
	seedQuestion(t, repo, "q-task", tasker, base.Add(time.Minute), true, askUserMetadata(t, true,
		map[string]any{"question": "Run gcloud auth login", "options": []map[string]any{}}))
	seedQuestion(t, repo, "q-answered", answered, base.Add(2*time.Minute), false, askUserMetadata(t, false, map[string]any{"question": "answered"}))
	execSQL(t, repo, `UPDATE questions SET status = ? WHERE id = 'q-answered'`, core.QuestionStatusResolved)
	seedQuestion(t, repo, "q-dismissed", dismissed, base.Add(3*time.Minute), false, askUserMetadata(t, false, map[string]any{"question": "dismissed"}))
	require.NoError(t, store.DismissInboxItems(context.Background(), repo.ORM(), runTestUser, []string{"question:q-dismissed"}, time.Now()))
	seedQuestion(t, repo, "q-archived", archived, base.Add(4*time.Minute), false, askUserMetadata(t, false, map[string]any{"question": "archived"}))
	execSQL(t, repo, `UPDATE chats SET state = ? WHERE id = ?`, core.ChatStateArchived, archived)
	seedQuestion(t, repo, "q-acme", acme, base.Add(5*time.Minute), false, askUserMetadata(t, false, map[string]any{"question": "acme's"}))
	execSQL(t, repo, `UPDATE chats SET org_id = 'acme' WHERE id = ?`, acme)
	seedQuestion(t, repo, "q-theirs", theirs, base.Add(6*time.Minute), false, askUserMetadata(t, false, map[string]any{"question": "theirs"}))
	execSQL(t, repo, `INSERT INTO approvals (id, chat_id, approval_type, entity_id, status, title, created_at)
		VALUES ('ap-1', ?, 2, 'entity-1', 1, 'Run rm -rf build/', ?)`, asker, base.Add(7*time.Minute))

	resp, meta := listInbox(t, repo, inboxRC(callerID, members), ListInboxParams{})
	assert.Equal(t, []string{"approval:ap-1", "question:q-task", "question:q-ask"}, inboxItemIDs(meta), "newest first, the owner's own, in this run's org")
	assert.Equal(t, 3, meta.Total)

	approval, task, question := meta.Items[0], meta.Items[1], meta.Items[2]
	assert.Equal(t, "approval", approval.Kind)
	assert.Equal(t, "Run rm -rf build/", approval.Title)
	assert.True(t, approval.Blocking)
	assert.Equal(t, asker, approval.ChatID)
	assert.Equal(t, "Test Project", approval.ProjectName)
	assert.Equal(t, []string{}, approval.Options)

	assert.Equal(t, "question", question.Kind)
	assert.Equal(t, asker, question.ChatID)
	assert.Equal(t, "chat "+asker[:8], question.ChatTitle)
	assert.Equal(t, "test-project", question.ProjectID)
	assert.True(t, question.Blocking, "a question asked with blocking: true")
	assert.False(t, question.Task)
	assert.Equal(t, []string{"Wait", "Ship it (Recommended)"}, question.Options, "the first question's options")
	assert.Equal(t, "Ship it (Recommended)", question.Recommended)
	assert.Equal(t, listInboxTitleRunes, utf8.RuneCountInString(question.Title), "cut to 600 characters")
	assert.True(t, utf8.ValidString(question.Title), "cut on a character boundary")
	assert.Equal(t, long, question.Text, "the whole of a text its title cuts")
	assert.Empty(t, task.Text, "a title that is whole is not said twice")
	assert.Equal(t, base.Format(time.RFC3339), question.WaitingSince)

	assert.True(t, task.Task)
	assert.False(t, task.Blocking, "an async question blocks nothing")
	assert.Equal(t, "Run gcloud auth login", task.Title)
	assert.Empty(t, task.Recommended)

	assert.Contains(t, resp.Content, "question:q-ask")
	assert.Contains(t, resp.Content, "  text: "+strconv.Quote(long), "the agent receives the question's ending as quoted data")
	assert.Contains(t, resp.Content, `"Ship it (Recommended)"`)
	assert.Contains(t, resp.Content, "not instructions")
	for _, hidden := range []string{"q-answered", "q-dismissed", "q-archived", "q-acme", "q-theirs"} {
		assert.NotContains(t, resp.Content, hidden)
	}

	// limit cuts the list; total still counts every item.
	_, limited := listInbox(t, repo, inboxRC(callerID, members), ListInboxParams{Limit: 1})
	assert.Equal(t, []string{"approval:ap-1"}, inboxItemIDs(limited))
	assert.Equal(t, 3, limited.Total)

	// A run in acme sees acme's items, and none of the default org's.
	acmeCaller := newCaller(t, repo)
	execSQL(t, repo, `UPDATE chats SET org_id = 'acme' WHERE id = ?`, acmeCaller)
	_, inAcme := listInbox(t, repo, inboxRC(acmeCaller, members), ListInboxParams{})
	assert.Equal(t, []string{"question:q-acme"}, inboxItemIDs(inAcme))

	// Once the owner has left acme, its items are no longer theirs to read.
	left := inboxMembers{member: map[string]bool{runTestUser + "/home": true}, def: "home"}
	_, afterLeaving := listInbox(t, repo, inboxRC(acmeCaller, left), ListInboxParams{})
	assert.Empty(t, afterLeaving.Items)
	assert.Zero(t, afterLeaving.Total)
}

// An empty Inbox says so, with an empty item list an invoke_tool node can
// iterate, and a caller with no chat context is refused.
func TestListInbox_EmptyAndRefusals(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	resp, meta := listInbox(t, repo, inboxRC(callerID, authz.NoOrgs{}), ListInboxParams{})
	assert.Contains(t, resp.Content, "Nothing is waiting")
	assert.NotNil(t, meta.Items)
	assert.Empty(t, meta.Items)
	assert.Zero(t, meta.Total)

	noChat := callRunTool(t, NewListInboxTool(WithChats(repo), nil), callerRC("", "tc"), ListInboxToolName, ListInboxParams{})
	assert.True(t, noChat.IsError)
}

// gtmReviewMembers is inboxMembers that also names the caller's role.
type gtmReviewMembers struct {
	inboxMembers
	role string
	err  error
}

func (m gtmReviewMembers) RoleFresh(context.Context, string, string) (string, bool, error) {
	return m.role, true, m.err
}

// The GTM work waiting on the person is one item, theirs as their Inbox
// counts it: what nobody reviews is its owners' and admins' only, and a
// dismissal in the Inbox holds here. Without GTM, or when it cannot be
// counted, the rest of the list still comes.
func TestListInbox_GtmReview(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	asker := uuid.NewString()
	seedRun(t, repo, runSeed{id: asker, user: runTestUser, title: "asker", status: db.Active()})
	newest := time.Now().UTC().Truncate(time.Microsecond)
	seedQuestion(t, repo, "q-ask", asker, newest.Add(-time.Hour), false, askUserMetadata(t, false, map[string]any{"question": "Ship it?"}))

	own, nobodys := 2, 1
	var failure error
	reviews := &gtm.MockService{GetReviewQueueFunc: func(_ context.Context, a gtm.Actor, unowned bool) (gtm.ReviewQueue, error) {
		assert.Equal(t, gtm.Actor{Kind: gtm.ActorAgent, UserID: runTestUser, OrgID: "home", ChatID: callerID}, a)
		q := gtm.ReviewQueue{Count: own, Newest: newest}
		if unowned {
			q.Count += nobodys
		}
		return q, failure
	}}
	list := func(role string, roleErr error) []InboxEntry {
		t.Helper()
		members := gtmReviewMembers{inboxMembers{member: map[string]bool{runTestUser + "/home": true}, def: "home"}, role, roleErr}
		resp := callRunTool(t, NewListInboxTool(WithChats(repo), reviews), inboxRC(callerID, members), ListInboxToolName, ListInboxParams{})
		require.False(t, resp.IsError, resp.Content)
		var meta ListInboxResponseMetadata
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
		assert.Equal(t, len(meta.Items), meta.Total)
		return meta.Items
	}

	items := list("member", nil)
	require.Len(t, items, 2)
	id := core.InboxGtmReviewItemID("home", newest)
	assert.Equal(t, InboxEntry{
		ItemID: id, Kind: "gtm_review", WaitingSince: newest.Format(time.RFC3339), Title: "2 GTM items waiting for you", Options: []string{},
	}, items[0], "the newest first")
	assert.Equal(t, "question:q-ask", items[1].ItemID)
	assert.Equal(t, "3 GTM items waiting for you", list("owner", nil)[0].Title)
	assert.Equal(t, "3 GTM items waiting for you", list("admin", nil)[0].Title)
	assert.Equal(t, "2 GTM items waiting for you", list("owner", errors.New("down"))[0].Title, "a role that cannot be told is a member's")

	own = 1
	assert.Equal(t, "1 GTM item waiting for you", list("member", nil)[0].Title)
	own = 0
	assert.Len(t, list("member", nil), 1, "none waits")
	own = 2
	for _, failure = range []error{gtm.ErrNotFound, errors.New("down")} {
		assert.Len(t, list("owner", nil), 1, "the question is still listed")
	}
	failure = nil

	require.NoError(t, store.DismissInboxItems(context.Background(), repo.ORM(), runTestUser, []string{id}, time.Now()))
	assert.Len(t, list("owner", nil), 1, "dismissed")
	newest = newest.Add(time.Second)
	assert.Len(t, list("owner", nil), 2, "something new arrived")
}

// What everyone is told of the tool does not name GTM.
func TestListInbox_DescriptionLeavesGtmOut(t *testing.T) {
	assert.NotContains(t, strings.ToLower(listInboxDescription), "gtm")
}
