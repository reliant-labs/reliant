// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/workflow/runtime"
)

type approvalProbeInput struct {
	Create ApprovalCreateInput
	// Next continues as new with this request once the first is raised.
	Next *ApprovalCreateInput
}

func approvalProbe(ctx workflow.Context, in approvalProbeInput) (ApprovalCreateOutput, error) {
	actx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})
	var out ApprovalCreateOutput
	if err := workflow.ExecuteActivity(actx, "ApprovalCreate", in.Create).Get(ctx, &out); err != nil {
		return out, err
	}
	if in.Next != nil {
		workflow.GetSignalChannel(ctx, "answered").Receive(ctx, nil)
		return out, workflow.NewContinueAsNewError(ctx, approvalProbe, approvalProbeInput{Create: *in.Next})
	}
	return out, nil
}

// On a real Temporal server, activity ids start again in every run of a
// workflow id: each run's request has a card of its own.
func TestApprovalCreate_EachRunHasItsOwnCard(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server")
	for _, how := range []string{"new run under the same id", "continue as new"} {
		for _, answered := range []bool{true, false} {
			name := how + "/first approved"
			if !answered {
				name = how + "/first still pending"
			}
			t.Run(name, func(t *testing.T) {
				h := NewIdempotencyTestHelper(t)
				defer h.Cleanup()
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
				defer cancel()
				chatID, _, _ := setupChatWithWorkflowAndThread(t, h.Repo())
				server, err := testsuite.StartDevServer(ctx, testsuite.DevServerOptions{LogLevel: "never"})
				require.NoError(t, err)
				defer func() { _ = server.Stop() }()
				c := server.Client()
				w := worker.New(c, "approvals", temporaltest.WorkerOptions(worker.Options{}))
				w.RegisterWorkflow(approvalProbe)
				w.RegisterActivityWithOptions(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, activity.RegisterOptions{Name: "ApprovalCreate"})
				require.NoError(t, w.Start())
				defer w.Stop()

				ask := func(call, title string) ApprovalCreateInput {
					return ApprovalCreateInput{ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: chatID, ThreadID: chatID, StepID: "execute_tools", Title: title, ToolCallID: call, ToolName: "enable_trigger"}
				}
				one, two := ask("call-one", "Turn on lane A"), ask("call-two", "Delete lane B")
				opts := client.StartWorkflowOptions{ID: chatID, TaskQueue: "approvals", WorkflowIDConflictPolicy: enumspb.WORKFLOW_ID_CONFLICT_POLICY_TERMINATE_EXISTING}
				in := approvalProbeInput{Create: one}
				if how == "continue as new" {
					in.Next = &two
				}
				run, err := c.ExecuteWorkflow(ctx, opts, approvalProbe, in)
				require.NoError(t, err)
				firstRun := run.GetRunID()
				testkit.Eventually(t, "the first request has its card", func() bool { return countRows(t, h, chatID) == 1 })
				if answered {
					_, err = h.DB().ExecContext(ctx, `UPDATE approvals SET status = $1, resolved_at = now() WHERE chat_id = $2`, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), chatID)
					require.NoError(t, err)
				}

				if how == "continue as new" {
					require.NoError(t, c.SignalWorkflow(ctx, chatID, "", "answered", nil))
				} else {
					var ignored ApprovalCreateOutput
					require.NoError(t, run.Get(ctx, &ignored))
					run, err = c.ExecuteWorkflow(ctx, opts, approvalProbe, approvalProbeInput{Create: two})
					require.NoError(t, err)
				}
				var got ApprovalCreateOutput
				require.NoError(t, run.Get(ctx, &got))
				last, err := c.DescribeWorkflowExecution(ctx, chatID, "")
				require.NoError(t, err)
				lastRun := last.GetWorkflowExecutionInfo().GetExecution().GetRunId()
				require.NotEqual(t, firstRun, lastRun, "two runs")

				var call string
				require.NoError(t, h.DB().QueryRowContext(ctx, `SELECT metadata::jsonb->>'tool_call_id' FROM approvals WHERE id = $1`, got.ApprovalID).Scan(&call))
				assert.False(t, got.AlreadyResolved, "nobody has answered the second request")
				assert.Equal(t, "call-two", call, "the second request has a card of its own")
				assert.Equal(t, 2, countRows(t, h, chatID))
			})
		}
	}
}

func countRows(t *testing.T, h *IdempotencyTestHelper, chatID string) (n int) {
	t.Helper()
	require.NoError(t, h.DB().QueryRow(`SELECT count(*) FROM approvals WHERE chat_id = $1`, chatID).Scan(&n))
	return n
}

// Two calls of one turn, the first at the position an approved card of an
// earlier run holds under the previous release's key: each asks on a card of
// its own.
func TestApprovalCreate_ATurnsCallsAskForThemselves(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server")
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	chatID, _, _ := setupChatWithWorkflowAndThread(t, h.Repo())
	server, err := testsuite.StartDevServer(ctx, testsuite.DevServerOptions{LogLevel: "never"})
	require.NoError(t, err)
	defer func() { _ = server.Stop() }()
	c := server.Client()
	w := worker.New(c, "approvals", temporaltest.WorkerOptions(worker.Options{}))
	turn := func(ctx workflow.Context, asks []ApprovalCreateInput) ([]ApprovalCreateOutput, error) {
		actx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second})
		futures, out := make([]workflow.Future, len(asks)), make([]ApprovalCreateOutput, len(asks))
		for i, ask := range asks {
			futures[i] = workflow.ExecuteActivity(actx, "ApprovalCreate", ask)
		}
		for i, f := range futures {
			if err := f.Get(ctx, &out[i]); err != nil {
				return nil, err
			}
		}
		return out, nil
	}
	w.RegisterWorkflowWithOptions(turn, workflow.RegisterOptions{Name: "turn"})
	w.RegisterActivityWithOptions(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, activity.RegisterOptions{Name: "ApprovalCreate"})
	require.NoError(t, w.Start())
	defer w.Stop()

	run := func(asks ...ApprovalCreateInput) (out []ApprovalCreateOutput) {
		r, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: chatID, TaskQueue: "approvals"}, "turn", asks)
		require.NoError(t, err)
		require.NoError(t, r.Get(ctx, &out))
		return out
	}
	ask := func(call, tool string) ApprovalCreateInput {
		return ApprovalCreateInput{ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: chatID, ThreadID: chatID, StepID: "execute_tools", Title: tool, ToolCallID: call, ToolName: tool}
	}
	earlier := run(ask("call-1", "delete_trigger"))[0]
	_, err = h.DB().ExecContext(ctx, `UPDATE approvals SET status = $1, resolved_at = now(), entity_id = regexp_replace(entity_id, '^.*:', chat_id || ':')`, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED))
	require.NoError(t, err)

	got := run(ask("call-2", "manage_machine"), ask("call-3", "manage_machine_pool"))
	for i, call := range []string{"call-2", "call-3"} {
		assert.False(t, got[i].AlreadyResolved, "nobody has answered %s", call)
		assert.NotEqual(t, earlier.ApprovalID, got[i].ApprovalID)
		var raisedFor string
		require.NoError(t, h.DB().QueryRowContext(ctx, `SELECT metadata::jsonb->>'tool_call_id' FROM approvals WHERE id = $1`, got[i].ApprovalID).Scan(&raisedFor))
		assert.Equal(t, call, raisedFor)
	}
	assert.Equal(t, 3, countRows(t, h, chatID))
}

// A lookup that fails says nothing about whether there is a card: the attempt
// fails retryably, and the next one finds the card there was.
func TestApprovalCreate_AFailedLookupIsRetried(t *testing.T) {
	testkit.Slow(t, "waits out Temporal's retry backoff")
	for name, failure := range map[string]error{
		"statement timeout":  &pgconn.PgError{Severity: "ERROR", Code: "57014", Message: "canceling statement due to statement timeout"},
		"database not there": &pgconn.PgError{Severity: "FATAL", Code: "57P01", Message: "terminating connection due to administrator command"},
	} {
		t.Run(name, func(t *testing.T) {
			h := NewIdempotencyTestHelper(t)
			defer h.Cleanup()
			chatID, _, _ := setupChatWithWorkflowAndThread(t, h.Repo())
			ask := ApprovalCreateInput{ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: chatID, ThreadID: chatID, StepID: "approve", Title: "Deploy?"}
			deps := approvalCreateDeps(rowreads.WithRepo(h.Repo()))
			lookups := deps.Approvals

			// A card is there, but the attempt cannot see it.
			raised := createInFreshEnv(t, h, ask)
			deps.Approvals = &failingLookup{ApprovalLookup: lookups, failures: 1, err: failure}
			blind := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
			blind.RegisterActivity(NewApprovalCreateActivity(deps).Execute)
			_, err := blind.ExecuteActivity(NewApprovalCreateActivity(deps).Execute, ask)
			require.Error(t, err, "it does not go on as if there were none")
			require.Equal(t, raised, createInFreshEnv(t, h, ask))

			_, err = h.DB().ExecContext(context.Background(), `DELETE FROM approvals`)
			require.NoError(t, err)
			lookup := &failingLookup{ApprovalLookup: lookups, failures: 2, err: failure}
			deps.Approvals = lookup
			registry := runtime.NewActivityRegistry(runtime.ActivityRegistryDeps{Store: wrapperStore{}, Workflows: wrapperStore{}})
			runtime.RegisterActivity[ApprovalCreateInput, ApprovalCreateOutput](registry, NewApprovalCreateActivity(deps))
			fn, err := registry.Get("ApprovalCreate")
			require.NoError(t, err)

			env := (&temporaltest.WorkflowTestSuite{}).NewTestWorkflowEnvironment()
			env.SetTestTimeout(time.Minute)
			env.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: "ApprovalCreate"})
			env.ExecuteWorkflow(func(ctx workflow.Context) (out ApprovalCreateOutput, err error) {
				// executeApprovalSignalFlow's options.
				actx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: 30 * time.Second, RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 3}})
				err = workflow.ExecuteActivity(actx, "ApprovalCreate", ask).Get(ctx, &out)
				return out, err
			})
			require.NoError(t, env.GetWorkflowError())
			var out ApprovalCreateOutput
			require.NoError(t, env.GetWorkflowResult(&out))
			assert.Zero(t, lookup.failures, "both failures were met")
			assert.Equal(t, 1, countRows(t, h, chatID))
			card, err := store.GetApproval(context.Background(), h.Repo().ORM(), out.ApprovalID)
			require.NoError(t, err)
			require.NotNil(t, card)
		})
	}
}

// failingLookup fails its first lookups with err.
type failingLookup struct {
	ApprovalLookup
	failures int
	err      error
}

func (l *failingLookup) GetApprovalByEntityID(ctx context.Context, entityID string) (*core.Approval, error) {
	if l.failures > 0 {
		l.failures--
		return nil, l.err
	}
	return l.ApprovalLookup.GetApprovalByEntityID(ctx, entityID)
}

// An attempt that timed out can commit its card after the next attempt has
// looked for one: that attempt waits on the card there is, and announces no
// second one.
func TestApprovalCreate_ACardCommittedAfterTheLookupIsTheOneWaitedOn(t *testing.T) {
	testkit.Slow(t, "records approvals in pgtest's Postgres")
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	chatID, _, _ := setupChatWithWorkflowAndThread(t, h.Repo())
	step := ApprovalCreateInput{ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: chatID, ThreadID: chatID, StepID: "approve", Title: "Deploy?"}
	call := step
	call.StepID, call.ToolCallID, call.ToolName = "execute_tools", "call", "enable_trigger"
	announced := func() (n int) {
		require.NoError(t, h.DB().QueryRowContext(ctx, `SELECT count(*) FROM chat_updates WHERE chat_id = $1 AND update_type = $2`, chatID, db.UpdateTypeApproval).Scan(&n))
		return n
	}
	// late is an attempt whose two lookups come before the other's commit.
	late := func(ask ApprovalCreateInput) (out ApprovalCreateOutput, err error) {
		deps := approvalCreateDeps(rowreads.WithRepo(h.Repo()))
		deps.Approvals = &earlyLookup{ApprovalLookup: deps.Approvals, early: 2}
		env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
		act := NewApprovalCreateActivity(deps)
		env.RegisterActivity(act.Execute)
		val, err := env.ExecuteActivity(act.Execute, ask)
		if err != nil {
			return out, err
		}
		require.NoError(t, val.Get(&out))
		return out, nil
	}
	for name, ask := range map[string]ApprovalCreateInput{"step": step, "call": call} {
		t.Run(name, func(t *testing.T) {
			_, err := h.DB().ExecContext(ctx, `DELETE FROM approvals`)
			require.NoError(t, err)
			first := createInFreshEnv(t, h, ask)
			before := announced()

			got, err := late(ask)
			require.NoError(t, err)
			assert.Equal(t, first, got)
			assert.Equal(t, before, announced(), "the card is announced once")

			_, err = h.DB().ExecContext(ctx, `UPDATE approvals SET status = $1, resolved_at = now(), action_taken = 'ok'`, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED))
			require.NoError(t, err)
			got, err = late(ask)
			require.NoError(t, err)
			assert.Equal(t, ApprovalCreateOutput{ApprovalID: first.ApprovalID, AlreadyResolved: true, Status: "approved", ActionTaken: "ok"}, got)
			assert.Equal(t, 1, countRows(t, h, chatID))
		})
	}

	t.Run("another request's card", func(t *testing.T) {
		_, err := h.DB().ExecContext(ctx, `DELETE FROM approvals`)
		require.NoError(t, err)
		other := createInFreshEnv(t, h, step)
		_, err = late(call)
		require.Error(t, err, "it is not taken for this request's")
		var refused *temporal.ApplicationError
		require.ErrorAs(t, err, &refused)
		assert.False(t, refused.NonRetryable())
		assert.NotEqual(t, other.ApprovalID, createInFreshEnv(t, h, call).ApprovalID, "the next attempt raises its own")
	})
}

// earlyLookup finds nothing in its first lookups.
type earlyLookup struct {
	ApprovalLookup
	early int
}

func (l *earlyLookup) GetApprovalByEntityID(ctx context.Context, entityID string) (*core.Approval, error) {
	if l.early > 0 {
		l.early--
		return nil, nil
	}
	return l.ApprovalLookup.GetApprovalByEntityID(ctx, entityID)
}

// A reset is a new run. One that goes back to before the request was raised
// asks again rather than trust the earlier run's card.
func TestApprovalCreate_AResetAsksAgain(t *testing.T) {
	testkit.Slow(t, "boots a Temporal dev server")
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	chatID, _, _ := setupChatWithWorkflowAndThread(t, h.Repo())
	server, err := testsuite.StartDevServer(ctx, testsuite.DevServerOptions{LogLevel: "never"})
	require.NoError(t, err)
	defer func() { _ = server.Stop() }()
	c := server.Client()
	w := worker.New(c, "approvals", temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflow(approvalProbe)
	w.RegisterActivityWithOptions(NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo()))).Execute, activity.RegisterOptions{Name: "ApprovalCreate"})
	require.NoError(t, w.Start())
	defer w.Stop()

	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: chatID, TaskQueue: "approvals"}, approvalProbe, approvalProbeInput{Create: ApprovalCreateInput{
		ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: chatID, ThreadID: chatID, StepID: "execute_tools", Title: "Turn on", ToolCallID: "call", ToolName: "enable_trigger",
	}})
	require.NoError(t, err)
	var first, second ApprovalCreateOutput
	require.NoError(t, run.Get(ctx, &first))
	_, err = h.DB().ExecContext(ctx, `UPDATE approvals SET status = $1, resolved_at = now() WHERE chat_id = $2`, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), chatID)
	require.NoError(t, err)

	// Event 4 is the first WorkflowTaskCompleted, the one that asked.
	reset, err := c.ResetWorkflowExecution(ctx, &workflowservice.ResetWorkflowExecutionRequest{
		Namespace: "default", WorkflowExecution: &commonpb.WorkflowExecution{WorkflowId: chatID, RunId: run.GetRunID()},
		WorkflowTaskFinishEventId: 4, RequestId: uuid.NewString(), Reason: "test",
	})
	require.NoError(t, err)
	require.NoError(t, c.GetWorkflow(ctx, chatID, reset.GetRunId()).Get(ctx, &second))
	assert.False(t, second.AlreadyResolved)
	assert.NotEqual(t, first.ApprovalID, second.ApprovalID)
}

// An existing row answers only the request it was raised for. The test
// environment always runs activity "0" of one workflow and run, so the row
// planted under that key is the one Execute looks up.
func TestApprovalCreate_AnExistingRowAnswersOnlyItsOwnRequest(t *testing.T) {
	testkit.Slow(t, "records approvals in pgtest's Postgres")
	const (
		workflowID  = "default-test-workflow-id"
		thisRun     = "default-test-run-id"
		key         = workflowID + ":" + thisRun + ":0"
		previousKey = workflowID + ":0" // the previous release's
	)
	h := NewIdempotencyTestHelper(t)
	defer h.Cleanup()
	ctx := context.Background()
	projectID, chatID, otherChat, subThread := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	h.CreateTestProject(ctx, projectID, "owner")
	h.CreateTestChat(ctx, chatID, projectID, "owner")
	require.NoError(t, rowreads.Of(h.Repo()).CreateChat(ctx, &db.Chat{ID: otherChat, ProjectID: projectID, UserID: "owner"}))
	h.CreateTestThread(ctx, otherChat, otherChat)
	h.CreateTestThread(ctx, chatID, subThread)

	call := ApprovalCreateInput{ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: workflowID, ThreadID: chatID, StepID: "execute_tools", Title: "Turn on", ToolCallID: "call", ToolName: "enable_trigger"}
	step := ApprovalCreateInput{ChatID: chatID, WorkflowID: chatID, TemporalWorkflowID: workflowID, ThreadID: chatID, StepID: "approve", Title: "Deploy?"}
	unnamed := step
	unnamed.StepID = ""
	pending := reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING
	statuses := map[reliantv1.ApprovalStatus]string{
		pending: "",
		reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED:  "approved",
		reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED:    "denied",
		reliantv1.ApprovalStatus_APPROVAL_STATUS_EXPIRED:   "timeout",
		reliantv1.ApprovalStatus_APPROVAL_STATUS_CANCELLED: "cancelled",
	}
	type row struct {
		chat, thread, title string
		meta                map[string]any
	}
	own := func(meta map[string]any) row { return row{chatID, chatID, "", meta} }
	callMeta := map[string]any{"run_id": thisRun, "tool_call_id": "call", "step_id": "execute_tools"}
	for _, tc := range []struct {
		name  string
		ask   ApprovalCreateInput
		row   row
		keys  []string
		reuse func(reliantv1.ApprovalStatus) bool
	}{
		{"its own call", call, own(callMeta), []string{key}, always},
		{"its own call, recorded by the previous release", call, own(map[string]any{"run_id": thisRun, "tool_call_id": "call"}), []string{previousKey}, always},
		{"its own step", step, own(map[string]any{"run_id": thisRun, "step_id": "approve"}), []string{key}, always},
		{"its own step, recorded by the previous release without the step", step, row{chatID, chatID, "Deploy?", map[string]any{"run_id": thisRun}}, []string{previousKey}, func(s reliantv1.ApprovalStatus) bool { return s == pending }},
		{"a step under another title, recorded without the step", step, row{chatID, chatID, "Roll back?", map[string]any{"run_id": thisRun}}, []string{previousKey}, never},
		{"a step without an id", unnamed, own(map[string]any{"run_id": thisRun, "step_id": ""}), []string{key}, always},
		{"a named step's row for one without an id", unnamed, own(map[string]any{"run_id": thisRun, "step_id": "approve"}), []string{key, previousKey}, never},
		{"another run", call, own(map[string]any{"run_id": "earlier", "tool_call_id": "call"}), []string{key, previousKey}, never},
		{"another run's step", step, own(map[string]any{"run_id": "earlier", "step_id": "approve"}), []string{key, previousKey}, never},
		{"another call", call, own(map[string]any{"run_id": thisRun, "tool_call_id": "other"}), []string{key, previousKey}, never},
		{"another step", step, own(map[string]any{"run_id": thisRun, "step_id": "other"}), []string{key, previousKey}, never},
		{"a step's row for a call", call, own(map[string]any{"run_id": thisRun, "step_id": "execute_tools"}), []string{key, previousKey}, never},
		{"a call's row for a step", step, own(callMeta), []string{key, previousKey}, never},
		{"another chat", call, row{otherChat, otherChat, "", callMeta}, []string{key, previousKey}, never},
		{"a sub-agent's call in an earlier run", call, row{chatID, subThread, "", map[string]any{"run_id": "earlier", "tool_call_id": "other"}}, []string{key, previousKey}, never},
		{"no run recorded", call, own(map[string]any{"tool_call_id": "call"}), []string{key, previousKey}, never},
		{"no call recorded", call, own(map[string]any{"run_id": thisRun}), []string{key, previousKey}, never},
		{"no metadata", call, own(nil), []string{key, previousKey}, never},
	} {
		for _, k := range tc.keys {
			for status, word := range statuses {
				t.Run(fmt.Sprintf("%s/%s/%s", tc.name, map[string]string{key: "current key", previousKey: "previous key"}[k], status), func(t *testing.T) {
					_, err := h.DB().ExecContext(ctx, `DELETE FROM approvals`)
					require.NoError(t, err)
					existing := plantApproval(t, h, k, tc.row.chat, tc.row.thread, tc.row.title, tc.row.meta, status)

					got := createInFreshEnv(t, h, tc.ask)
					if tc.reuse(status) {
						assert.Equal(t, existing, got.ApprovalID)
						assert.Equal(t, status != pending, got.AlreadyResolved)
						assert.Equal(t, word, got.Status)
						return
					}
					assert.NotEqual(t, existing, got.ApprovalID)
					assert.False(t, got.AlreadyResolved, "nobody has answered this request")
					card, err := store.GetApproval(ctx, h.Repo().ORM(), got.ApprovalID)
					require.NoError(t, err)
					require.NotNil(t, card, "the new card is on record")
					assert.Equal(t, int32(pending), card.Status)
					assert.Equal(t, tc.ask.Title, card.Title)
					before, err := store.GetApproval(ctx, h.Repo().ORM(), existing)
					require.NoError(t, err)
					assert.Equal(t, int32(status), before.Status, "the earlier card is left as it was")
				})
			}
		}
	}

	t.Run("a retry finds the card it raised", func(t *testing.T) {
		for _, ask := range []ApprovalCreateInput{call, step, unnamed} {
			_, err := h.DB().ExecContext(ctx, `DELETE FROM approvals`)
			require.NoError(t, err)
			first := createInFreshEnv(t, h, ask)
			assert.Equal(t, first, createInFreshEnv(t, h, ask))
			_, err = h.DB().ExecContext(ctx, `UPDATE approvals SET status = $1, resolved_at = now()`, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED))
			require.NoError(t, err)
			answered := createInFreshEnv(t, h, ask)
			assert.Equal(t, first.ApprovalID, answered.ApprovalID, "the answer to it is not asked for again")
			assert.Equal(t, "approved", answered.Status)
			// A worker of the previous release looks under its own key only,
			// so it never takes this card for another request's.
			seen, err := store.GetApprovalByEntityID(ctx, h.Repo().ORM(), previousKey)
			require.NoError(t, err)
			assert.Nil(t, seen)
		}
	})

	// Another request's row holds the key: every attempt comes to the same
	// card of its own, before and after it is answered.
	t.Run("a retry finds the card it raised beside another request's", func(t *testing.T) {
		_, err := h.DB().ExecContext(ctx, `DELETE FROM approvals`)
		require.NoError(t, err)
		other := plantApproval(t, h, key, chatID, chatID, "", map[string]any{"run_id": thisRun, "tool_call_id": "other"}, pending)
		for i, ask := range []ApprovalCreateInput{call, step, unnamed} {
			first := createInFreshEnv(t, h, ask)
			assert.NotEqual(t, other, first.ApprovalID)
			assert.False(t, first.AlreadyResolved)
			assert.Equal(t, first, createInFreshEnv(t, h, ask))

			_, err = h.DB().ExecContext(ctx, `UPDATE approvals SET status = $1, resolved_at = now() WHERE id = $2`, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), first.ApprovalID)
			require.NoError(t, err)
			answered := createInFreshEnv(t, h, ask)
			assert.Equal(t, first.ApprovalID, answered.ApprovalID, "the answer to it is not asked for again")
			assert.True(t, answered.AlreadyResolved)
			assert.Equal(t, "approved", answered.Status)
			assert.Equal(t, i+2, countRows(t, h, chatID), "one card for each request")
		}
	})

	t.Run("both keys held by other requests", func(t *testing.T) {
		for _, ask := range []ApprovalCreateInput{call, step, unnamed} {
			for status := range statuses {
				_, err := h.DB().ExecContext(ctx, `DELETE FROM approvals`)
				require.NoError(t, err)
				for _, k := range []string{key, replacementEntityID(key, ask)} {
					plantApproval(t, h, k, chatID, chatID, "", map[string]any{"run_id": thisRun, "tool_call_id": "other"}, status)
				}

				_, err = attemptCreate(t, h, ask)
				var refused *temporal.ApplicationError
				require.ErrorAs(t, err, &refused)
				assert.True(t, refused.NonRetryable(), "another attempt finds the same rows")
				assert.Equal(t, 2, countRows(t, h, chatID), "nor is a third card raised")
			}
		}
	})
}

func always(reliantv1.ApprovalStatus) bool { return true }
func never(reliantv1.ApprovalStatus) bool  { return false }

// createInFreshEnv raises in as activity "0" of the test environment's run,
// as every attempt of one activity does.
func createInFreshEnv(t *testing.T, h *IdempotencyTestHelper, in ApprovalCreateInput) ApprovalCreateOutput {
	t.Helper()
	out, err := attemptCreate(t, h, in)
	require.NoError(t, err)
	return out
}

// attemptCreate is createInFreshEnv for an attempt that may fail.
func attemptCreate(t *testing.T, h *IdempotencyTestHelper, in ApprovalCreateInput) (out ApprovalCreateOutput, err error) {
	t.Helper()
	env := (&temporaltest.WorkflowTestSuite{}).NewTestActivityEnvironment()
	act := NewApprovalCreateActivity(approvalCreateDeps(rowreads.WithRepo(h.Repo())))
	env.RegisterActivity(act.Execute)
	val, err := env.ExecuteActivity(act.Execute, in)
	if err != nil {
		return out, err
	}
	require.NoError(t, val.Get(&out))
	return out, nil
}

func plantApproval(t *testing.T, h *IdempotencyTestHelper, entityID, chatID, threadID, title string, meta map[string]any, status reliantv1.ApprovalStatus) string {
	t.Helper()
	a := &core.Approval{ID: uuid.NewString(), ChatID: chatID, ThreadID: &threadID, ApprovalType: int32(reliantv1.ApprovalType_APPROVAL_TYPE_TOOL_CALL), EntityID: entityID, Status: int32(status), Title: title, CreatedAt: time.Now().UTC()}
	if meta != nil {
		raw, err := json.Marshal(meta)
		require.NoError(t, err)
		s := string(raw)
		a.Metadata = &s
	}
	if status != reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING {
		a.ResolvedAt = &a.CreatedAt
	}
	require.NoError(t, store.CreateApprovalIfAbsent(context.Background(), h.Repo().ORM(), (*db.Approval)(a)))
	return a.ID
}
