// Copyright (c) 2025 Reliant Labs
package triggers

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/linearissue"
	"github.com/reliant-labs/reliant/internal/integrations/provenance"
	"github.com/reliant-labs/reliant/internal/integrations/webhook/linear"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// Linear's loop guard end to end, with nothing faked but Linear and Temporal:
// runs write through the real write ledger (over a fake Linear answer), the
// echoes are parsed by the real Linear parser from its constructed fixtures
// (internal/integrations/webhook/linear/testdata), and they are accepted by
// the real intake and origin enricher, and launched by the real firer.
//
// The fixtures' issue is ENG-42 (99999999-...-999999999999).

const (
	linIssueUUID = "99999999-9999-4999-8999-999999999999"
	linTodo      = "77777777-7777-4777-8777-777777777771"
	linInProg    = "77777777-7777-4777-8777-777777777772"
	linReady     = "66666666-6666-4666-8666-666666666661"
	linUI        = "66666666-6666-4666-8666-666666666663"
	linAssignee  = "55555555-5555-4555-8555-555555555555"
)

const linearCommentWorkflow = `name: linear-reply
triggers:
  - name: on-push
    integration:
      integration: linear
      events: [comment.created, issue.state_changed, issue.labeled, issue.assigned, issue.created, issue.updated]
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`

func newLinearScenario(t *testing.T, workflow string) *scenario {
	t.Helper()
	s := newScenario(t, workflow)
	s.trigger.Config = json.RawMessage(`{"integration":"linear","events":["comment.created","issue.state_changed","issue.labeled","issue.assigned","issue.created","issue.updated"]}`)
	require.NoError(t, triggertest.Update(context.Background(), s.repo, s.trigger))
	return s
}

// linearRunner stands in for Linear: it answers with result, after running
// during (an event arriving while the call is in flight), if set.
type linearRunner struct {
	result *httpaction.Result
	during func()
}

func (r linearRunner) RunAuthenticated(_ context.Context, _ *reliantv1.IntegrationManifest, a *reliantv1.ActionSpec, params map[string]any, _ httpaction.CredentialSource, _ httpaction.CallSite) (*httpaction.Result, error) {
	if a.GetId() == "issue.get" {
		return &httpaction.Result{StatusCode: 200, Data: map[string]any{"id": linIssueUUID}}, nil
	}
	if a.GetId() != "issue.create" && params["issue_id"] != linIssueUUID {
		return nil, fmt.Errorf("write did not use the resolved issue UUID: %v", params["issue_id"])
	}
	if r.during != nil {
		r.during()
	}
	return r.result, nil
}

// writeLinear makes a Linear call as a run of workflow through the real
// recorder, and returns the run's chat id.
func (s *scenario) writeLinear(t *testing.T, workflow, action string, params, result map[string]any, during func()) string {
	t.Helper()
	ctx := context.Background()
	chatID := s.nextWriterChat
	s.nextWriterChat = ""
	if chatID == "" {
		chatID = uuid.NewString()
		wfID := uuid.NewString()
		now := time.Now().UTC()
		name := workflow
		require.NoError(t, rowreads.Of(s.repo).CreateChat(ctx, &db.Chat{
			ID: chatID, Title: workflow, ProjectID: s.trigger.ProjectID, UserID: s.userID, WorkflowName: &name, WorkflowID: &wfID,
			CreatedAt: now, UpdatedAt: now, LastActive: now,
		}))
	}
	runner := linearRunner{result: &httpaction.Result{StatusCode: 200, Data: result}, during: during}
	site := httpaction.CallSite{RunID: chatID, ExecutionKey: s.nextExecutionKey}
	s.nextExecutionKey = ""
	_, err := s.recorder.Wrap(runner).RunAuthenticated(ctx, &reliantv1.IntegrationManifest{Id: "linear", Actions: []*reliantv1.ActionSpec{{Id: "issue.get"}}}, mutatingAction(action), params, nil, site)
	require.NoError(t, err)
	return chatID
}

// deliverLinear parses a Linear fixture (tweaked) and hands each event it
// carries to the trigger, returning the outcome per event type (and label).
func (s *scenario) deliverLinear(t *testing.T, fixture, delivery string, tweak func(doc, data map[string]any)) map[string]*AcceptResult {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "integrations", "webhook", "linear", "testdata", fixture+".json"))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	if tweak != nil {
		tweak(doc, doc["data"].(map[string]any))
	}
	body, err := json.Marshal(doc)
	require.NoError(t, err)
	parsed, err := linear.Parse(body)
	require.NoError(t, err)
	require.NotEmpty(t, parsed.Events)
	out := map[string]*AcceptResult{}
	for _, ev := range parsed.Events {
		key := ev.Type
		if l := ev.Attributes["label"]; l != "" {
			key += ":" + l
		}
		attrs := make(map[string]any, len(ev.Attributes))
		for k, v := range ev.Attributes {
			attrs[k] = v
		}
		res, err := s.intake.Accept(context.Background(), s.trigger, InboundEvent{
			Kind: core.TriggerEventKindIntegration, DedupeKey: s.trigger.ID + ":" + delivery + ":" + ev.DeliveryID, OccurredAt: ev.OccurredAt,
			Payload: map[string]any{"integration": "linear", "event": ev.Type, "account": ev.AccountKey, "resource": ev.ResourceKey,
				"delivery_id": ev.DeliveryID, "attributes": attrs, "data": ev.Data},
			Sender: ev.Sender, Echo: ev.Echo,
		}, AcceptOptions{})
		require.NoError(t, err)
		out[key] = res
	}
	return out
}

func (s *scenario) fire(t *testing.T, res *AcceptResult, delivery, id string) string {
	t.Helper()
	_ = res
	out, err := s.firer.Fire(context.Background(), EventFireInput{TriggerID: s.trigger.ID, Kind: core.TriggerEventKindIntegration, DedupeKey: s.trigger.ID + ":" + delivery + ":" + id})
	require.NoError(t, err)
	require.Equal(t, string(core.TriggerEventLaunched), out.Outcome, out.Reason)
	return out.ChatID
}

// ourComment makes the parsed Comment.create fixture the echo of a comment
// with this id and body.
func ourComment(id, body string) func(doc, data map[string]any) {
	return func(_ map[string]any, data map[string]any) {
		data["id"], data["body"] = id, body
	}
}

// The acceptance test of R6: a workflow on comment.created that comments
// runs exactly once. A person's comment starts it; its own comment comes back
// as comment.created and is skipped, naming the run; a person's next comment
// on the same issue starts it again.
func TestALinearWorkflowThatCommentsOnCommentCreatedRunsOnce(t *testing.T) {
	s := newLinearScenario(t, linearCommentWorkflow)
	launched := 0

	person := s.deliverLinear(t, "Comment.create", "d-person", nil)["comment.created"]
	require.Equal(t, core.TriggerEventPending, person.Outcome, person.Detail)
	commentDelivery := firstDelivery(t, s, "Comment.create", nil)
	run := s.fire(t, person, "d-person", commentDelivery)
	launched++

	// The run replies on ENG-42, through the ledger.
	reply := "Looked at it: the retry loop never backs off."
	s.nextWriterChat = run
	s.writeLinear(t, scenarioWorkflow, "comment.create", map[string]any{"issue_id": "ENG-42", "body": reply},
		map[string]any{"id": "c0ffee00-0000-4000-8000-000000000001", "url": "https://linear.app/example/issue/ENG-42#comment-c0ffee00"}, nil)

	echo := s.deliverLinear(t, "Comment.create", "d-echo", ourComment("c0ffee00-0000-4000-8000-000000000001", reply))["comment.created"]
	assert.Equal(t, core.TriggerEventSkipped, echo.Outcome, "its own comment does not restart it")
	assert.Contains(t, echo.Detail, "caused by run "+run+" of this workflow (exact match)")

	next := s.deliverLinear(t, "Comment.create", "d-person-2", ourComment("bbbbbbbb-bbbb-4bbb-8bbb-0000000000ff", "Thanks, and the timeout?"))["comment.created"]
	assert.Equal(t, core.TriggerEventPending, next.Outcome, "a person's next comment still fires: %s", next.Detail)
	assert.Equal(t, 1, launched)
}

// firstDelivery is the DeliveryID the parser gives a fixture's first event.
func firstDelivery(t *testing.T, _ *scenario, fixture string, tweak func(doc, data map[string]any)) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "integrations", "webhook", "linear", "testdata", fixture+".json"))
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(raw, &doc))
	if tweak != nil {
		tweak(doc, doc["data"].(map[string]any))
	}
	body, err := json.Marshal(doc)
	require.NoError(t, err)
	parsed, err := linear.Parse(body)
	require.NoError(t, err)
	return parsed.Events[0].DeliveryID
}

// The webhook can arrive while the comment.create call is still in flight:
// the intent row is committed, the comment's id is not. The echo is still
// ours, by the issue and the body's digest. Once the call has returned, only
// the comment's own id is ours: a person posting the same words on the same
// issue moments later still fires.
func TestALinearEchoThatBeatsTheResponseIsStillOurs(t *testing.T) {
	s := newLinearScenario(t, linearCommentWorkflow)
	body := "Fixed in the latest build."
	var inFlight, otherWorkspace *AcceptResult
	run := s.writeLinear(t, scenarioWorkflow, "comment.create", map[string]any{"issue_id": "ENG-42", "body": body},
		map[string]any{"id": "c0ffee00-0000-4000-8000-000000000002"}, func() {
			otherWorkspace = s.deliverLinear(t, "Comment.create", "d-other-workspace", func(doc, data map[string]any) {
				ourComment("c0ffee00-0000-4000-8000-000000000003", body)(doc, data)
				doc["organizationId"] = "11111111-1111-4111-8111-000000000002"
				data["issueId"] = "99999999-9999-4999-8999-000000000002"
				data["issue"].(map[string]any)["id"] = "99999999-9999-4999-8999-000000000002"
			})["comment.created"]
			inFlight = s.deliverLinear(t, "Comment.create", "d-race", ourComment("c0ffee00-0000-4000-8000-000000000002", body))["comment.created"]
		})
	require.NotNil(t, otherWorkspace)
	assert.Equal(t, core.TriggerEventPending, otherWorkspace.Outcome, "identical identifier and body in another workspace must fire")
	require.NotNil(t, inFlight)
	assert.Equal(t, core.TriggerEventSkipped, inFlight.Outcome)
	assert.Contains(t, inFlight.Detail, "caused by run "+run+" of this workflow (intent match)")

	same := s.deliverLinear(t, "Comment.create", "d-copy", ourComment("bbbbbbbb-bbbb-4bbb-8bbb-0000000000aa", body))["comment.created"]
	assert.Equal(t, core.TriggerEventPending, same.Outcome, "a person's identical words are not our comment once its id is known: %s", same.Detail)
}

func TestLinearLegacyIdentifierIntentNeverMatchesAcrossWorkspaces(t *testing.T) {
	c := provenance.Correlation{
		ObjectKind: provenance.KindComment, Events: []string{"comment.created"},
		BodySHA256: provenance.BodyDigest("identical reply"),
	}
	w := &core.IntegrationWrite{
		Integration: "linear", Scope: provenance.LinearScope("ENG-42"),
		Target: provenance.LinearScope("ENG-42"), Correlation: c.Map(),
		Status: core.IntegrationWriteIntent,
	}
	for _, issue := range []string{linIssueUUID, "99999999-9999-4999-8999-000000000002"} {
		echo := &provenance.Echo{
			Correlation: c, EventType: "comment.created", Scope: provenance.LinearScope(issue),
			AltScope: provenance.LinearScope("ENG-42"), Target: provenance.LinearScope(issue),
		}
		assert.False(t, intentMatches(w, echo), "legacy identifier alone cannot establish a workspace")
	}
}

// One update that adds a label and moves the state is several events, each
// judged on its own: what the run set is skipped, what a person set in the
// same update fires. A person's other change to the same issue, the same
// change to another issue, and an issue.updated or issue.created (which an
// issue.update never causes) all fire.
func TestLinearIssueUpdateEchoesAreJudgedOneByOne(t *testing.T) {
	s := newLinearScenario(t, linearCommentWorkflow)
	run := s.writeLinear(t, scenarioWorkflow, "issue.update",
		map[string]any{"issue_id": linIssueUUID, "state_id": linInProg, "add_label_ids": []any{linReady}, "assignee_id": linAssignee},
		map[string]any{"id": linIssueUUID, "identifier": "ENG-42"}, nil)

	// labels_added: agent:ready (ours) and ui (a person's), plus the state.
	got := s.deliverLinear(t, "Issue.update.labels_added", "d-mixed", func(doc, data map[string]any) {
		doc["updatedFrom"].(map[string]any)["stateId"] = linTodo
		data["stateId"] = linInProg
		data["state"] = map[string]any{"id": linInProg, "name": "In Progress", "type": "started", "color": "#f2c94c"}
	})
	assert.Equal(t, core.TriggerEventSkipped, got["issue.labeled:agent:ready"].Outcome)
	assert.Contains(t, got["issue.labeled:agent:ready"].Detail, "caused by run "+run)
	assert.Equal(t, core.TriggerEventPending, got["issue.labeled:ui"].Outcome, "the label a person added fires")
	assert.Equal(t, core.TriggerEventSkipped, got["issue.state_changed"].Outcome)

	assigned := s.deliverLinear(t, "Issue.update.assigned", "d-assign", nil)["issue.assigned"]
	assert.Equal(t, core.TriggerEventSkipped, assigned.Outcome, "the run assigned it")
	other := s.deliverLinear(t, "Issue.update.assigned", "d-assign-other", func(_, data map[string]any) {
		data["assigneeId"] = "55555555-5555-4555-8555-0000000000bb"
		data["assignee"] = map[string]any{"id": "55555555-5555-4555-8555-0000000000bb", "name": "Someone Else"}
	})["issue.assigned"]
	assert.Equal(t, core.TriggerEventPending, other.Outcome, "assigning someone else is a person's change")

	// The same issue moved to another state: a person.
	todo := s.deliverLinear(t, "Issue.update.state", "d-back", func(doc, data map[string]any) {
		doc["updatedFrom"].(map[string]any)["stateId"] = linInProg
		data["stateId"] = linTodo
		data["state"] = map[string]any{"id": linTodo, "name": "Todo", "type": "unstarted", "color": "#e2e2e2"}
	})["issue.state_changed"]
	assert.Equal(t, core.TriggerEventPending, todo.Outcome)

	// The very same change on another issue: a person.
	elsewhere := s.deliverLinear(t, "Issue.update.state", "d-elsewhere", func(_, data map[string]any) {
		data["id"], data["identifier"] = "99999999-9999-4999-8999-000000000043", "ENG-43"
	})["issue.state_changed"]
	assert.Equal(t, core.TriggerEventPending, elsewhere.Outcome)

	// issue.updated and issue.created are never an update's echo.
	updated := s.deliverLinear(t, "Issue.update.fields", "d-fields", nil)["issue.updated"]
	assert.Equal(t, core.TriggerEventPending, updated.Outcome)
	created := s.deliverLinear(t, "Issue.create", "d-created", nil)["issue.created"]
	assert.Equal(t, core.TriggerEventPending, created.Outcome)
}

// A workflow on issue.created that creates an issue runs once: the issue it
// made comes back as issue.created, and issue.labeled for each label it was
// created with, and none of them restarts it, whether they arrive while the
// call is in flight or long after. An issue a person creates still does.
func TestALinearWorkflowThatCreatesAnIssueIsNotRestartedByIt(t *testing.T) {
	const executionKey = "run-1:create/temporal-run/7"
	ours := linearissue.ID(executionKey)
	// ourIssue makes the Issue.create fixture the echo of the created issue.
	ourIssue := func(_, data map[string]any) { data["id"], data["identifier"] = ours, "ENG-99" }
	create := func(s *scenario, during func()) string {
		s.nextExecutionKey = executionKey
		return s.writeLinear(t, scenarioWorkflow, "issue.create",
			map[string]any{"team_id": "22222222-2222-4222-8222-222222222222", "title": "Checkout page times out", "label_ids": []any{linReady}},
			map[string]any{"id": ours, "identifier": "ENG-99", "url": "https://linear.app/example/issue/ENG-99"}, during)
	}
	const bug = "issue.labeled:bug"

	t.Run("echo arrives before the response", func(t *testing.T) {
		s := newLinearScenario(t, linearCommentWorkflow)
		var got map[string]*AcceptResult
		run := create(s, func() { got = s.deliverLinear(t, "Issue.create", "d-race", ourIssue) })
		for _, event := range []string{"issue.created", "issue.labeled:agent:ready"} {
			assert.Equal(t, core.TriggerEventSkipped, got[event].Outcome, "%s: %s", event, got[event].Detail)
			assert.Contains(t, got[event].Detail, "caused by run "+run+" of this workflow (intent match)", event)
		}
		assert.Equal(t, core.TriggerEventPending, got[bug].Outcome, "a label the run did not set (Linear's automation) fires")
	})

	t.Run("echo arrives after the window", func(t *testing.T) {
		s := newLinearScenario(t, linearCommentWorkflow)
		run := create(s, nil)
		_, err := s.repo.SQLConn(context.Background()).ExecContext(context.Background(),
			`UPDATE integration_writes SET created_at = created_at - interval '11 minutes' WHERE integration = 'linear'`)
		require.NoError(t, err)
		got := s.deliverLinear(t, "Issue.create", "d-late", ourIssue)["issue.created"]
		assert.Equal(t, core.TriggerEventSkipped, got.Outcome, got.Detail)
		assert.Contains(t, got.Detail, "caused by run "+run+" of this workflow (exact match)")
	})

	t.Run("a person's issue still fires", func(t *testing.T) {
		s := newLinearScenario(t, linearCommentWorkflow)
		var during map[string]*AcceptResult
		create(s, func() { during = s.deliverLinear(t, "Issue.create", "d-person-race", nil) })
		assert.Equal(t, core.TriggerEventPending, during["issue.created"].Outcome, "while ours is in flight")
		assert.Equal(t, core.TriggerEventPending, during["issue.labeled:agent:ready"].Outcome)
		after := s.deliverLinear(t, "Issue.create", "d-person", func(_, data map[string]any) {
			data["id"], data["identifier"] = "99999999-9999-4999-8999-000000000044", "ENG-44"
		})["issue.created"]
		assert.Equal(t, core.TriggerEventPending, after.Outcome, after.Detail)
	})
}

// After the window, a person making the identical change fires: the intent
// match only looks back IntentWindow.
func TestALinearChangeAfterTheWindowIsAPersons(t *testing.T) {
	s := newLinearScenario(t, linearCommentWorkflow)
	s.writeLinear(t, scenarioWorkflow, "issue.update", map[string]any{"issue_id": "ENG-42", "state_id": linInProg}, map[string]any{"id": linIssueUUID}, nil)
	_, err := s.repo.SQLConn(context.Background()).ExecContext(context.Background(),
		`UPDATE integration_writes SET created_at = created_at - interval '11 minutes' WHERE integration = 'linear'`)
	require.NoError(t, err)
	got := s.deliverLinear(t, "Issue.update.state", "d-later", nil)["issue.state_changed"]
	assert.Equal(t, core.TriggerEventPending, got.Outcome, got.Detail)
}

// Suppression follows GitHub's: by default only the writing workflow's own
// echo is skipped. Another workflow's write fires this one.
func TestAnotherLinearWorkflowsWriteFiresTheDefault(t *testing.T) {
	s := newLinearScenario(t, linearCommentWorkflow)
	s.writeLinear(t, "triage-bot", "issue.update", map[string]any{"issue_id": "ENG-42", "state_id": linInProg}, map[string]any{"id": linIssueUUID}, nil)
	got := s.deliverLinear(t, "Issue.update.state", "d-other-wf", nil)["issue.state_changed"]
	assert.Equal(t, core.TriggerEventPending, got.Outcome, got.Detail)
	row, err := rowreads.Of(s.repo).GetTriggerEventByDedupe(context.Background(), core.TriggerEventKindIntegration,
		s.trigger.ID+":d-other-wf:"+firstDelivery(t, s, "Issue.update.state", nil))
	require.NoError(t, err)
	require.NotNil(t, row.Origin)
	assert.True(t, row.Origin.CausedByReliant)
	assert.Equal(t, core.OriginIntent, row.Origin.Confidence)
	assert.Equal(t, "triage-bot", row.Origin.Workflow)
	assert.False(t, row.Origin.SameWorkflow)
}

// Two workflows that re-trigger each other through Linear comments, with
// origin_filter: "true", stop at the lineage cap: 5 launches.
func TestALinearLoopStopsAtTheCap(t *testing.T) {
	const wf = `name: linear-reply
triggers:
  - name: on-push
    integration: {integration: linear, events: [comment.created]}
    origin_filter: "true"
entry: [a]
nodes:
  - id: a
    type: approval
    args: {title: ok}
`
	s := newLinearScenario(t, wf)
	launched := 0
	for hop := 1; hop <= 12; hop++ {
		body := fmt.Sprintf("hop %d", hop)
		id := fmt.Sprintf("c0ffee00-0000-4000-8000-%012d", hop)
		s.writeLinear(t, scenarioWorkflow, "comment.create", map[string]any{"issue_id": "ENG-42", "body": body}, map[string]any{"id": id}, nil)
		delivery := fmt.Sprintf("d-%d", hop)
		res := s.deliverLinear(t, "Comment.create", delivery, ourComment(id, body))["comment.created"]
		if res.Outcome != core.TriggerEventPending {
			assert.Contains(t, res.Detail, "loop guard", "hop %d: %s", hop, res.Detail)
			break
		}
		s.nextWriterChat = s.fire(t, res, delivery, firstDelivery(t, s, "Comment.create", ourComment(id, body)))
		launched++
	}
	assert.Equal(t, 5, launched, "origin_filter is true, so only the lineage cap stops the loop")
}
