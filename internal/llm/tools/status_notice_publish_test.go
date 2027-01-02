package tools

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/db"
)

// fakeNoticeCards is the card actions' half of the fake: what the control
// plane previews, and what it was asked to apply.
type fakeNoticeCards struct {
	preview    StatusNoticePreview
	previewErr error
	previewed  []StatusNoticeChange
	applied    []StatusNoticeGranted
	applyErr   error
	result     StatusNotice
}

func (f *fakeStatusNotices) PreviewStatusNotice(_ context.Context, _, _ string, change StatusNoticeChange) (StatusNoticePreview, error) {
	f.calls++
	f.cards.previewed = append(f.cards.previewed, change)
	return f.cards.preview, f.cards.previewErr
}

func (f *fakeStatusNotices) ApplyStatusNotice(_ context.Context, _ string, granted StatusNoticeGranted) (StatusNotice, error) {
	f.calls++
	f.cards.applied = append(f.cards.applied, granted)
	return f.cards.result, f.cards.applyErr
}

func noticeCards() *fakeStatusNotices {
	return &fakeStatusNotices{cards: fakeNoticeCards{
		preview: StatusNoticePreview{
			OrgID: "org-1", EnvironmentName: "prod", Title: "API errors", Body: "Fixed.",
			PagePublic: true, PageURL: "https://status.example.com", Hash: "status_notice:abc", GrantRequestJSON: `{"incidentId":"si_1"}`,
		},
		result: StatusNotice{ID: "si_1", Title: "API errors", Revision: 5, Updates: []StatusNoticeUpdate{{ID: "su_2", State: "published", PublishedAt: "2027-03-01T22:00:00Z"}}},
	}}
}

const publishCall = `{"action":"publish","environment":"prod","incident_id":"si_1","update_id":"su_2","expected_revision":4}`

// approvedNoticeExec is the execution of a call whose card the owner approved with a
// grant, as the workflow records it.
func approvedNoticeExec() automationpolicy.Execution {
	return automationpolicy.Execution{
		ChatID: "root-chat", RunID: "root-run",
		Approvals:          map[string]string{"call": "status_notice:abc"},
		StatusNoticeGrants: map[string]string{"call": "grant-1"},
	}
}

func noticeTool(f *fakeStatusNotices) Tool {
	return NewManageStatusNoticeTool(triggerCallerStore{chat: &db.Chat{UserID: "owner", ProjectID: "proj"}}, f)
}

func prepareNotice(t *testing.T, f *fakeStatusNotices, input string, exec automationpolicy.Execution, unattended bool) (ActivationPreview, bool, error) {
	t.Helper()
	return noticeTool(f).(AutomationApprovalTool).PrepareAutomation(changeCtx(exec), ToolCall{ID: "call", Name: ToolManageStatusNotice, Input: input}, unattended)
}

func runNotice(t *testing.T, f *fakeStatusNotices, input string, exec automationpolicy.Execution) ToolResponse {
	t.Helper()
	resp, err := noticeTool(f).Run(changeCtx(exec), ToolCall{ID: "call", Name: ToolManageStatusNotice, Input: input})
	require.NoError(t, err)
	return resp
}

func TestStatusNoticeActionsRaiseACardThatAlwaysAsks(t *testing.T) {
	for input, title := range map[string]string{
		publishCall: "Publish a status notice on prod",
		`{"action":"hide","environment":"prod","incident_id":"si_1","update_id":"su_2","expected_revision":4,"reason":"wrong component"}`: "Take down a status notice on prod",
		`{"action":"cancel","environment":"prod","maintenance_id":"sm_1","expected_revision":2}`:                                          "Cancel a maintenance window on prod",
		`{"action":"change","environment":"prod","maintenance_id":"sm_1","expected_revision":2,"end_now":true}`:                           "End a maintenance window now on prod",
		`{"action":"change","environment":"prod","maintenance_id":"sm_1","expected_revision":2,"silence_alerts":false}`:                   "Change a maintenance window on prod",
	} {
		f := noticeCards()
		preview, ask, err := prepareNotice(t, f, input, automationpolicy.Execution{RunID: "root-run"}, false)
		require.NoError(t, err, input)
		require.True(t, ask, input)
		assert.Equal(t, title, preview.Title, input)
		assert.True(t, preview.AlwaysAsk, "no approval setting answers it")
		assert.Equal(t, "status_notice:abc", preview.Hash)
		require.NotNil(t, preview.StatusNotice)
		assert.Equal(t, `{"incidentId":"si_1"}`, preview.StatusNotice.GrantRequestJSON)
		assert.Empty(t, f.cards.applied, "previewing publishes nothing")
	}
}

// Reading and drafting need no card.
func TestStatusNoticeDraftsRaiseNoCard(t *testing.T) {
	for _, input := range []string{
		`{"action":"list","environment":"prod"}`,
		`{"action":"draft_update","incident_id":"si_1","expected_revision":1,"status":"monitoring","body":"b"}`,
		`{"action":"discard_draft","incident_id":"si_1","update_id":"su_1","expected_revision":1}`,
	} {
		for _, unattended := range []bool{false, true} {
			f := noticeCards()
			_, ask, err := prepareNotice(t, f, input, automationpolicy.Execution{}, unattended)
			require.NoError(t, err, input)
			assert.False(t, ask, input)
			assert.Zero(t, f.calls, input)
		}
	}
}

func TestStatusNoticeActionsNeedTheirArguments(t *testing.T) {
	for input, want := range map[string]string{
		`{"action":"publish","incident_id":"si_1","update_id":"su_2","expected_revision":4}`:                                                         "publish needs environment",
		`{"action":"publish","environment":"prod","incident_id":"si_1","expected_revision":4}`:                                                       "publish needs update_id",
		`{"action":"publish","environment":"prod","incident_id":"si_1","update_id":"su_2","expected_revision":4,"body":"x"}`:                         "body does not apply to publish",
		`{"action":"hide","environment":"prod","incident_id":"si_1","update_id":"su_2","expected_revision":4}`:                                       "hide needs reason",
		`{"action":"cancel","environment":"prod","incident_id":"si_1","expected_revision":4}`:                                                        "cancel needs maintenance_id",
		`{"action":"change","environment":"prod","maintenance_id":"sm_1","expected_revision":2}`:                                                     "change needs one of title",
		`{"action":"change","environment":"prod","maintenance_id":"sm_1","expected_revision":2,"end_now":true,"ends_at":"2027-03-01T23:00:00Z"}`:     "end_now and ends_at",
		`{"action":"publish","environment":"prod","incident_id":"si_1","update_id":"su_2","expected_revision":4,"chat_id":"other","run_id":"other"}`: `additional properties`,
	} {
		f := noticeCards()
		resp := runNotice(t, f, input, approvedNoticeExec())
		assert.True(t, resp.IsError, input)
		assert.Contains(t, resp.Content, want, input)
		assert.Zero(t, f.calls, input)
	}
}

// The chat and run are the server's record of what it is executing, whatever
// the arguments say; the grant is the one the card was approved with.
func TestStatusNoticeApprovedCallUsesTheServersChatRunAndGrant(t *testing.T) {
	f := noticeCards()
	resp := runNotice(t, f, publishCall, approvedNoticeExec())
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, []StatusNoticeGranted{{
		OrgID: "org-1", GrantRequestJSON: `{"incidentId":"si_1"}`, GrantID: "grant-1", ChatID: "root-chat", RunID: "root-run",
	}}, f.cards.applied)
	assert.Equal(t, `Published update su_2 of "API errors" (id si_1, revision 5) at 2027-03-01T22:00:00Z. The page is public at https://status.example.com.`, resp.Content)
}

func TestStatusNoticeNothingRunsWithoutTheCardsApprovalAndGrant(t *testing.T) {
	for name, drop := range map[string]func(e *automationpolicy.Execution){
		"no approval":      func(e *automationpolicy.Execution) { e.Approvals = nil },
		"no grant":         func(e *automationpolicy.Execution) { e.StatusNoticeGrants = nil },
		"no run":           func(e *automationpolicy.Execution) { e.RunID = "" },
		"no chat":          func(e *automationpolicy.Execution) { e.ChatID = "" },
		"unattended":       func(e *automationpolicy.Execution) { e.Unattended = true },
		"another call's":   func(e *automationpolicy.Execution) { e.StatusNoticeGrants = map[string]string{"other": "grant-1"} },
		"another approval": func(e *automationpolicy.Execution) { e.Approvals = map[string]string{"call": "status_notice:other"} },
	} {
		f := noticeCards()
		exec := approvedNoticeExec()
		drop(&exec)
		resp := runNotice(t, f, publishCall, exec)
		assert.True(t, resp.IsError, name)
		assert.Contains(t, resp.Content, "Nothing changed", name)
		assert.Empty(t, f.cards.applied, name)
	}
}

// The notice changed between the click and the call.
func TestStatusNoticeChangedAfterApprovalDoesNothing(t *testing.T) {
	f := noticeCards()
	f.cards.preview.Hash = "status_notice:changed"
	resp := runNotice(t, f, publishCall, approvedNoticeExec())
	assert.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "no longer what the card showed")
	assert.Empty(t, f.cards.applied)
}

func TestStatusNoticeUnattendedIsRefusedWithoutACard(t *testing.T) {
	f := noticeCards()
	_, ask, err := prepareNotice(t, f, publishCall, automationpolicy.Execution{RunID: "root-run"}, true)
	require.Error(t, err)
	assert.False(t, ask)
	assert.Contains(t, ActivationRefusalReason(err), "nobody is attending this run")
	assert.Zero(t, f.calls)
}

func TestStatusNoticeNotOffered(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		runID string
	}{
		"the control plane or server takes none": {ErrStatusNoticeNotOffered, "root-run"},
		"a run with no id":                       {nil, ""},
	} {
		f := noticeCards()
		f.cards.previewErr = tc.err
		_, ask, err := prepareNotice(t, f, publishCall, automationpolicy.Execution{RunID: tc.runID}, false)
		require.Error(t, err, name)
		assert.False(t, ask, name)
		assert.Contains(t, ActivationRefusalReason(err), `a person does it in the Reliant app`, name)
		assert.Empty(t, f.cards.applied, name)
	}
}

// No sign-in: nothing was sent, so nothing changed.
func TestStatusNoticeWithoutASignInChangesNothing(t *testing.T) {
	f := noticeCards()
	f.cards.applyErr = svcerr.FailedPrecondition("no live sign-in to act as the user")
	resp := runNotice(t, f, publishCall, approvedNoticeExec())
	assert.Contains(t, resp.Content, "Nothing changed.")
}

// Text with hidden characters gets no card: the model is told which.
func TestStatusNoticeHiddenCharactersRaiseNoCard(t *testing.T) {
	f := noticeCards()
	f.cards.preview.HiddenCharacters = []string{"U+202E"}
	f.cards.preview.Body = "Fixed <U+202E>."
	_, ask, err := prepareNotice(t, f, publishCall, automationpolicy.Execution{RunID: "root-run"}, false)
	require.Error(t, err)
	assert.False(t, ask)
	reason := ActivationRefusalReason(err)
	assert.Contains(t, reason, "(U+202E)")
	assert.Contains(t, reason, "Fixed <U+202E>.")
	assert.Contains(t, reason, "Draft the text again")
}

func TestStatusNoticeRefusalsSayWhatToDo(t *testing.T) {
	for reason, want := range map[string]string{
		"status_grant_expired":          "shows a new card",
		"status_grant_missing":          "shows a new card",
		"status_grant_mismatch":         "shows a new card",
		"status_notice_changed":         "shows a new card",
		"status_revision_conflict":      "shows a new card",
		"status_grant_not_accepted":     "the person does it",
		"status_run_statement_invalid":  "the person does it",
		"status_text_hidden_characters": "Draft it again",
		"scope_missing":                 "status:publish",
	} {
		f := noticeCards()
		f.cards.applyErr = &StatusNoticeAPIError{Code: "failed_precondition", Reason: reason}
		resp := runNotice(t, f, publishCall, approvedNoticeExec())
		assert.True(t, resp.IsError, reason)
		assert.Contains(t, resp.Content, want, reason)
		assert.Contains(t, resp.Content, "Nothing changed.", reason)
	}
	// Left the organization.
	f := noticeCards()
	f.cards.applyErr = &StatusNoticeAPIError{Code: "not_found", Message: "environment not found"}
	resp := runNotice(t, f, publishCall, approvedNoticeExec())
	assert.Contains(t, resp.Content, "left the organization")
}

// A grant works once, and control-plane spends it in the transaction that
// publishes, so "used" means done: say so, and show the notice.
func TestStatusNoticeGrantUsedMeansDone(t *testing.T) {
	f := noticeCards()
	f.cards.applyErr = &StatusNoticeAPIError{Code: "failed_precondition", Reason: "status_grant_used"}
	f.page = StatusPageView{Incidents: []StatusNotice{{ID: "si_1", Title: "API errors", Revision: 5, Updates: []StatusNoticeUpdate{{ID: "su_2", State: "published"}}}}}
	resp := runNotice(t, f, publishCall, approvedNoticeExec())
	assert.False(t, resp.IsError)
	assert.Contains(t, resp.Content, "It was already done")
	assert.Contains(t, resp.Content, `"state":"published"`)
	assert.Len(t, f.cards.applied, 1)
}

// A lost answer is never repeated: the notice is read, past the first page,
// and only if it is found is anything said about it.
func TestStatusNoticeLostAnswerReadsTheNotice(t *testing.T) {
	others := make([]StatusNotice, 120)
	for i := range others {
		others[i] = StatusNotice{ID: fmt.Sprintf("si_other_%d", i)}
	}
	mine := StatusNotice{ID: "si_1", Title: "API errors", Revision: 5, Updates: []StatusNoticeUpdate{
		{ID: "su_1", State: "published", Body: "older"}, {ID: "su_2", State: "published", Body: "Fixed."},
	}}
	for name, lost := range map[string]error{
		"unavailable": &StatusNoticeAPIError{Code: "unavailable"},
		"aborted":     &StatusNoticeAPIError{Code: "aborted"},
		"transport":   errors.New("connection reset by peer"),
	} {
		f := noticeCards()
		f.cards.applyErr = lost
		f.page = StatusPageView{Incidents: append(append([]StatusNotice{}, others...), mine)}
		resp := runNotice(t, f, publishCall, approvedNoticeExec())
		assert.True(t, resp.IsError, name)
		assert.Contains(t, resp.Content, "it is not known whether this was done", name)
		assert.Contains(t, resp.Content, "Do not call it again", name)
		assert.Contains(t, resp.Content, `"body":"Fixed."`, name)
		assert.NotContains(t, resp.Content, "older", name)
		assert.NotContains(t, resp.Content, "Nothing changed", name)
		assert.Len(t, f.cards.applied, 1, name)
	}

	// Not found within the pages read: unknown.
	f := noticeCards()
	f.cards.applyErr = &StatusNoticeAPIError{Code: "unavailable"}
	many := make([]StatusNotice, 50*statusNoticeReadPages)
	for i := range many {
		many[i] = StatusNotice{ID: fmt.Sprintf("si_other_%d", i)}
	}
	f.page = StatusPageView{Incidents: append(many, mine)}
	resp := runNotice(t, f, publishCall, approvedNoticeExec())
	assert.Contains(t, resp.Content, "what it shows is unknown")
	assert.NotContains(t, resp.Content, "Fixed.")
}
