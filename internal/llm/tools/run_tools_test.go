// Copyright (c) 2025 Reliant Labs
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
)

// --- fakes for the injected collaborators ---

type fakeRunStarter struct {
	mu       sync.Mutex
	requests []StartRunRequest
	err      error
	// repo, when set, records the launch the way the real launcher does, so a
	// test can drive lineage and the concurrency count through the real DB.
	repo *db.TestDB
}

func (f *fakeRunStarter) StartRun(ctx context.Context, req StartRunRequest) (StartedRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	if f.err != nil {
		return StartedRun{}, f.err
	}
	chatID := uuid.NewString()
	if f.repo != nil {
		seedRun(nil, f.repo, runSeed{id: chatID, user: "test-user", status: db.Active()})
		_, err := rowreads.Of(f.repo).CreateTriggerEvent(ctx, &core.TriggerEvent{
			ID: uuid.NewString(), UserID: req.OwnerUserID, Kind: core.TriggerEventKindAgentStartRun,
			DedupeKey: req.DedupeKey, OccurredAt: time.Now().UTC(),
			Payload: map[string]any{"parent_chat_id": req.ParentChatID},
			Outcome: core.TriggerEventLaunched, ChatID: &chatID,
		})
		if err != nil {
			return StartedRun{}, err
		}
	}
	return StartedRun{ChatID: chatID, RunID: "temporal-run-" + chatID}, nil
}

func (f *fakeRunStarter) calls() []StartRunRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]StartRunRequest(nil), f.requests...)
}

type fakeRunController struct {
	pauses, resumes, cancels []string
	deliveries               []string
	threads                  []string
	notDeliveredReason       string
	stoppedSubAgents         int
	senders                  []RunSender
	resumeResult             RunResumeResult
	delivered                bool
	err                      error
}

func (f *fakeRunController) PauseRun(_ context.Context, userID, chatID string) error {
	f.pauses = append(f.pauses, userID+"/"+chatID)
	return f.err
}

func (f *fakeRunController) ResumeRun(_ context.Context, userID, chatID string) (RunResumeResult, error) {
	f.resumes = append(f.resumes, userID+"/"+chatID)
	return f.resumeResult, f.err
}

func (f *fakeRunController) CancelRun(_ context.Context, userID, chatID string) error {
	f.cancels = append(f.cancels, userID+"/"+chatID)
	return f.err
}

func (f *fakeRunController) DeliverToRun(_ context.Context, userID, chatID, thread, message string, from RunSender) (RunDelivery, error) {
	f.threads = append(f.threads, thread)
	f.deliveries = append(f.deliveries, userID+"/"+chatID+"/"+message)
	f.senders = append(f.senders, from)
	if !f.delivered {
		return RunDelivery{NotDeliveredReason: f.notDeliveredReason}, f.err
	}
	return RunDelivery{Delivered: f.delivered, MessageID: "msg-1", StoppedSubAgents: f.stoppedSubAgents}, f.err
}

// --- fixtures ---

type runSeed struct {
	id      string
	user    string
	title   string
	project string
	status  db.WorkflowStatus
}

// seedRun creates a chat whose root workflow (id == chat id) is in the given
// state, which is what chats read back as RootStatus.
func seedRun(t *testing.T, repo *db.TestDB, seed runSeed) {
	if t != nil {
		t.Helper()
	}
	ctx := context.Background()
	now := time.Now()
	if seed.project == "" {
		seed.project = "test-project"
	}
	workflowName := "builtin://agent"
	workflowID := seed.id
	err := rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: seed.id, Title: seed.title, ProjectID: seed.project, UserID: seed.user,
		WorkflowName: &workflowName, WorkflowID: &workflowID,
		State: db.ChatStateIdle, CreatedAt: now, UpdatedAt: now, LastActive: now,
	})
	if t != nil {
		require.NoError(t, err)
	}
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: seed.id, ChatID: seed.id, CreatedAt: now})
	if t != nil {
		require.NoError(t, err)
	}
	err = rowreads.WorkflowsOf(repo).CreateWorkflow(ctx, &db.Workflow{
		ID: seed.id, ChatID: seed.id, WorkflowName: workflowName, Thread: seed.id,
		Status: seed.status, CreatedAt: now,
	})
	if t != nil {
		require.NoError(t, err)
	}
}

// callerRC builds the tool context of an agent running in chat callerID. The
// tool call id is carried the way ToolWrapper carries it, so dedupe is real.
func callerRC(callerID, toolCallID string) *rctx.ToolContext {
	ctx := context.WithValue(context.Background(), ctxkeys.ToolCallContextKey,
		&ctxkeys.ToolCallContext{CurrentToolCallID: toolCallID})
	return rctx.NewToolContext(noLaunch(ctx), callerID, callerID, nil, nil)
}

func callRunTool(t *testing.T, tool Tool, rc *rctx.ToolContext, name string, params any) ToolResponse {
	t.Helper()
	input, err := json.Marshal(params)
	require.NoError(t, err)
	// The wrapper stamps call.ID onto the context as the current tool call id,
	// so the id the test chose in callerRC must travel as the call's own.
	callID := "call-1"
	if tc, ok := rc.Value(ctxkeys.ToolCallContextKey).(*ctxkeys.ToolCallContext); ok && tc.CurrentToolCallID != "" {
		callID = tc.CurrentToolCallID
	}
	resp, err := tool.Run(rc, ToolCall{ID: callID, Name: name, Input: string(input)})
	require.NoError(t, err)
	return resp
}

const runTestUser = "test-user"

// A caller chat owned by runTestUser, ready for tools to act as.
func newCaller(t *testing.T, repo *db.TestDB) string {
	t.Helper()
	id := uuid.NewString()
	seedRun(t, repo, runSeed{id: id, user: runTestUser, title: "caller", status: db.Active()})
	return id
}

// --- ownership ---

// Every run_id must belong to the calling chat's user, and a run that exists
// but is someone else's must be indistinguishable from one that does not exist
// — otherwise the tool is an oracle for other users' chat ids.
func TestRunTools_RejectARunTheUserDoesNotOwn(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	callerID := newCaller(t, repo)
	foreign := uuid.NewString()
	seedRun(t, repo, runSeed{id: foreign, user: "someone-else", title: "secret", status: db.Active()})
	missing := uuid.NewString()

	ctl := &fakeRunController{delivered: true}
	cases := []struct {
		name string
		tool Tool
		call func(runID string) any
	}{
		{GetRunToolName, NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM())), func(id string) any { return GetRunParams{RunID: id} }},
		{ControlRunToolName, NewControlRunTool(WithChats(repo), ctl), func(id string) any { return ControlRunParams{RunID: id, Action: "cancel"} }},
		{SendToRunToolName, NewSendToRunTool(WithChats(repo), ctl), func(id string) any { return SendToRunParams{RunID: id, Message: "hi"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rc := callerRC(callerID, "tc-own")
			foreignResp := callRunTool(t, tc.tool, rc, tc.name, tc.call(foreign))
			missingResp := callRunTool(t, tc.tool, rc, tc.name, tc.call(missing))

			require.True(t, foreignResp.IsError, "a foreign run must be refused: %q", foreignResp.Content)
			assert.Contains(t, foreignResp.Content, "not found")
			assert.NotContains(t, foreignResp.Content, "secret", "must not leak the foreign run's title")
			assert.NotContains(t, foreignResp.Content, "someone-else", "must not leak the owner")

			// Same words for both — apart from the id they echo back.
			assert.Equal(t,
				strings.ReplaceAll(foreignResp.Content, foreign, "RUN"),
				strings.ReplaceAll(missingResp.Content, missing, "RUN"),
				"existence must not be observable")
		})
	}
	assert.Empty(t, ctl.cancels, "an unowned run must never reach the lifecycle")
	assert.Empty(t, ctl.deliveries, "an unowned run must never be messaged")
}

func TestListRuns_OnlyListsTheCallersRuns(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	callerID := newCaller(t, repo)
	mine := uuid.NewString()
	seedRun(t, repo, runSeed{id: mine, user: runTestUser, title: "mine", status: db.Active()})
	theirs := uuid.NewString()
	seedRun(t, repo, runSeed{id: theirs, user: "someone-else", title: "theirs", status: db.Active()})

	resp := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc"), ListRunsToolName, ListRunsParams{})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, mine)
	assert.NotContains(t, resp.Content, theirs, "another user's run must never be listed")
	assert.Contains(t, resp.Content, "this run (you)", "the caller's own run is marked")
}

// --- self-control ---

func TestRunTools_RejectManagingTheirOwnRun(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()

	callerID := newCaller(t, repo)
	ctl := &fakeRunController{delivered: true}
	rc := callerRC(callerID, "tc-self")

	for _, action := range []string{"pause", "resume", "cancel"} {
		resp := callRunTool(t, NewControlRunTool(WithChats(repo), ctl), rc, ControlRunToolName,
			ControlRunParams{RunID: callerID, Action: action})
		require.True(t, resp.IsError, "control_run %s on yourself must be refused", action)
		assert.Contains(t, resp.Content, "spawn_stop", "the refusal points at the right tool")
	}
	resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), rc, SendToRunToolName,
		SendToRunParams{RunID: callerID, Message: "talking to myself"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "spawn_send")

	assert.Empty(t, ctl.pauses)
	assert.Empty(t, ctl.resumes)
	assert.Empty(t, ctl.cancels)
	assert.Empty(t, ctl.deliveries)
}

// An owner can always stop a run of theirs, also one whose chat they can no
// longer use; resuming it keeps asking for one they can.
func TestControlRun_StopsARunWhoseProjectIsScheduledForDeletion(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	now := time.Now().UTC()
	projectID := "stopping-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(context.Background(), &db.Project{
		ID: projectID, UserID: runTestUser, Name: "Stopping", Path: "/tmp/" + projectID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	running, paused := uuid.NewString(), uuid.NewString()
	seedRun(t, repo, runSeed{id: running, user: runTestUser, project: projectID, status: db.Active()})
	seedRun(t, repo, runSeed{id: paused, user: runTestUser, project: projectID, status: db.Paused()})
	_, err := repo.ORM().Bun().NewRaw("UPDATE projects SET delete_after = ? WHERE id = ?", now.Add(time.Hour), projectID).Exec(context.Background())
	require.NoError(t, err)

	ctl := &fakeRunController{}
	control := func(runID, action string) ToolResponse {
		return callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, action), ControlRunToolName,
			ControlRunParams{RunID: runID, Action: action})
	}
	for _, action := range []string{"pause", "cancel"} {
		resp := control(running, action)
		require.False(t, resp.IsError, "%s: %s", action, resp.Content)
	}
	assert.Equal(t, []string{runTestUser + "/" + running}, ctl.pauses)
	assert.Equal(t, []string{runTestUser + "/" + running}, ctl.cancels)

	resp := control(paused, "resume")
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "not found")
	assert.Empty(t, ctl.resumes)
}

// --- control_run maps onto the right lifecycle method ---

func TestControlRun_EachActionCallsTheRightLifecycleMethod(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	cases := []struct {
		action string
		state  db.WorkflowStatus
		check  func(t *testing.T, ctl *fakeRunController, target string)
	}{
		{"pause", db.Active(), func(t *testing.T, ctl *fakeRunController, target string) {
			assert.Equal(t, []string{runTestUser + "/" + target}, ctl.pauses)
			assert.Empty(t, ctl.resumes)
			assert.Empty(t, ctl.cancels)
		}},
		{"resume", db.Paused(), func(t *testing.T, ctl *fakeRunController, target string) {
			assert.Equal(t, []string{runTestUser + "/" + target}, ctl.resumes)
			assert.Empty(t, ctl.pauses)
			assert.Empty(t, ctl.cancels)
		}},
		{"cancel", db.Active(), func(t *testing.T, ctl *fakeRunController, target string) {
			assert.Equal(t, []string{runTestUser + "/" + target}, ctl.cancels)
			assert.Empty(t, ctl.pauses)
			assert.Empty(t, ctl.resumes)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.action, func(t *testing.T) {
			target := uuid.NewString()
			seedRun(t, repo, runSeed{id: target, user: runTestUser, status: tc.state})
			ctl := &fakeRunController{resumeResult: RunResumeResult{Resumed: true}}

			resp := callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, "tc-"+tc.action),
				ControlRunToolName, ControlRunParams{RunID: target, Action: tc.action})
			require.False(t, resp.IsError, resp.Content)
			tc.check(t, ctl, target)
		})
	}
}

func TestControlRun_RefusesNonsenseTransitionsWithoutCallingTheLifecycle(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	cases := []struct {
		name, action string
		state        db.WorkflowStatus
		wantError    bool
		wantText     string
	}{
		{"pause a finished run", "pause", db.Completed(), true, "nothing to pause"},
		{"resume a cancelled run", "resume", db.Cancelled(), true, "cannot be resumed"},
		{"resume a running run", "resume", db.Active(), false, "already running"},
		{"cancel a finished run", "cancel", db.Completed(), false, "already finished"},
		{"pause a paused run", "pause", db.Paused(), false, "already paused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			target := uuid.NewString()
			seedRun(t, repo, runSeed{id: target, user: runTestUser, status: tc.state})
			ctl := &fakeRunController{}
			resp := callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
				ControlRunToolName, ControlRunParams{RunID: target, Action: tc.action})
			assert.Equal(t, tc.wantError, resp.IsError, resp.Content)
			assert.Contains(t, resp.Content, tc.wantText)
			assert.Empty(t, ctl.pauses)
			assert.Empty(t, ctl.resumes)
			assert.Empty(t, ctl.cancels)
		})
	}
}

// A run that failed waiting for its machine is queued and starts when the
// machine connects, so there is something to cancel. A failed run that is not
// queued has finished.
func TestControlRun_CancelsAFailedRunOnlyWhileItIsQueuedForItsMachine(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	queued, ended := uuid.NewString(), uuid.NewString()
	seedRun(t, repo, runSeed{id: queued, user: runTestUser, status: db.Failed()})
	seedRun(t, repo, runSeed{id: ended, user: runTestUser, status: db.Failed()})
	_, err := rowreads.WithRepo(repo).SetChatQueuedForMachine(context.Background(), queued, true)
	require.NoError(t, err)

	ctl := &fakeRunController{}
	resp := callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		ControlRunToolName, ControlRunParams{RunID: ended, Action: "cancel"})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "already finished (failed)")
	assert.Empty(t, ctl.cancels)

	resp = callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, "tc2"),
		ControlRunToolName, ControlRunParams{RunID: queued, Action: "cancel"})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "will not start when the machine connects")
	assert.Equal(t, []string{runTestUser + "/" + queued}, ctl.cancels)
}

func TestControlRun_ReportsALifecycleFailureInsteadOfClaimingSuccess(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	target := uuid.NewString()
	seedRun(t, repo, runSeed{id: target, user: runTestUser, status: db.Active()})

	ctl := &fakeRunController{err: errors.New("temporal unreachable")}
	resp := callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		ControlRunToolName, ControlRunParams{RunID: target, Action: "cancel"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "temporal unreachable")

	// A resume the run service could not serve in place is an error too.
	paused := uuid.NewString()
	seedRun(t, repo, runSeed{id: paused, user: runTestUser, status: db.Paused()})
	ctl = &fakeRunController{resumeResult: RunResumeResult{Resumed: false, Detail: "workflow session was interrupted"}}
	resp = callRunTool(t, NewControlRunTool(WithChats(repo), ctl), callerRC(callerID, "tc2"),
		ControlRunToolName, ControlRunParams{RunID: paused, Action: "resume"})
	require.True(t, resp.IsError)
	assert.Contains(t, resp.Content, "interrupted")
}

// --- send_to_run ---

// send_to_run must follow RunService.SignalRun: only live runs receive a
// message, and a run that is not live reports delivered=false instead of being
// started. A pending chat is "live" to the status predicate, but delivering to
// it would have to start it, which is start_run's job.
func TestSendToRun_NonLiveRunReportsNotDeliveredAndNeverStarts(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	for name, state := range map[string]db.WorkflowStatus{
		"completed": db.Completed(), "failed": db.Failed(), "cancelled": db.Cancelled(), "pending": db.Pending(),
	} {
		t.Run(name, func(t *testing.T) {
			target := uuid.NewString()
			seedRun(t, repo, runSeed{id: target, user: runTestUser, status: state})
			ctl := &fakeRunController{delivered: true}

			resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
				SendToRunToolName, SendToRunParams{RunID: target, Message: "wake up"})
			require.False(t, resp.IsError, "a non-live run is an outcome, not an error: %s", resp.Content)
			assert.Contains(t, resp.Content, "Not delivered")

			var meta SendToRunResponseMetadata
			require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
			assert.False(t, meta.Delivered)
			assert.Equal(t, name, meta.State)
			assert.Empty(t, ctl.deliveries, "nothing may reach a run that is not live")
		})
	}
}

// send_to_run names the agent a message is for with thread, and a live run
// with no agent running says so plainly instead of claiming a delivery.
func TestSendToRun_TargetsAThreadAndReportsNoRunningAgent(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	target := uuid.NewString()
	seedRun(t, repo, runSeed{id: target, user: runTestUser, status: db.Active()})

	ctl := &fakeRunController{delivered: true}
	resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		SendToRunToolName, SendToRunParams{RunID: target, Thread: " implement ", Message: "status?"})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, []string{"implement"}, ctl.threads, "the named agent reaches the messenger")

	ctl = &fakeRunController{notDeliveredReason: errreason.RunNoListeningAgent}
	resp = callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		SendToRunToolName, SendToRunParams{RunID: target, Message: "anyone?"})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, "Not delivered: no agent is running in run "+target)
	var meta SendToRunResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	assert.False(t, meta.Delivered)
}

func TestSendToRun_LiveRunIsDeliveredThroughTheMessenger(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	for name, state := range map[string]db.WorkflowStatus{"running": db.Active(), "paused": db.Paused()} {
		t.Run(name, func(t *testing.T) {
			target := uuid.NewString()
			seedRun(t, repo, runSeed{id: target, user: runTestUser, status: state})
			ctl := &fakeRunController{delivered: true}

			resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
				SendToRunToolName, SendToRunParams{RunID: target, Message: "status?"})
			require.False(t, resp.IsError, resp.Content)
			assert.Equal(t, []string{runTestUser + "/" + target + "/status?"}, ctl.deliveries)
			assert.Equal(t, []RunSender{{ThreadID: callerID}}, ctl.senders,
				"the message is the calling run's (its main thread), never its user's")

			var meta SendToRunResponseMetadata
			require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
			assert.True(t, meta.Delivered)
			assert.Equal(t, "msg-1", meta.MessageID)
			assert.Contains(t, resp.Content, "NOT necessarily read", "the receipt must not overclaim")
		})
	}
}

// The receipt says so when the run has sub-agents the message did not resume,
// and a refusal for a named thread says a stopped one was not resumed.
func TestSendToRun_SaysAStoppedSubAgentWasNotResumed(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	target := uuid.NewString()
	seedRun(t, repo, runSeed{id: target, user: runTestUser, status: db.Paused()})
	send := func(ctl *fakeRunController, thread string) (string, SendToRunResponseMetadata) {
		resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
			SendToRunToolName, SendToRunParams{RunID: target, Thread: thread, Message: "status?"})
		require.False(t, resp.IsError, resp.Content)
		var meta SendToRunResponseMetadata
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
		return resp.Content, meta
	}

	content, meta := send(&fakeRunController{delivered: true, stoppedSubAgents: 2}, "")
	assert.Contains(t, content, "NOT resumed: 2 of its sub-agents")
	assert.Equal(t, 2, meta.StoppedSubAgents)

	content, _ = send(&fakeRunController{delivered: true}, "")
	assert.NotContains(t, content, "NOT resumed")

	content, meta = send(&fakeRunController{notDeliveredReason: errreason.RunNoListeningAgent}, "agent-thread")
	assert.Contains(t, content, "it was NOT resumed")
	assert.False(t, meta.Delivered)
}

func TestSendToRun_SubjectTravelsWithTheMessage(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	target := uuid.NewString()
	seedRun(t, repo, runSeed{id: target, user: runTestUser, status: db.Active()})
	ctl := &fakeRunController{delivered: true}

	resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		SendToRunToolName, SendToRunParams{RunID: target, Message: "details", Subject: "  PR stuck: review asked for changes "})
	require.False(t, resp.IsError, resp.Content)
	assert.Equal(t, []RunSender{{ThreadID: callerID, Subject: "PR stuck: review asked for changes"}}, ctl.senders)

	resp = callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		SendToRunToolName, SendToRunParams{RunID: target, Message: "details", Subject: "two\nlines"})
	assert.True(t, resp.IsError, "a multi-line subject is refused, not cut")
	assert.Len(t, ctl.senders, 1, "a refused subject delivers nothing")
}

// The run can finish between the tool's read and the messenger's write; the
// messenger's own delivered=false must surface as not delivered.
func TestSendToRun_MessengerReportingNotDeliveredIsNotDelivered(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	target := uuid.NewString()
	seedRun(t, repo, runSeed{id: target, user: runTestUser, status: db.Active()})

	ctl := &fakeRunController{delivered: false}
	resp := callRunTool(t, NewSendToRunTool(WithChats(repo), ctl), callerRC(callerID, "tc"),
		SendToRunToolName, SendToRunParams{RunID: target, Message: "late"})
	require.False(t, resp.IsError)
	assert.Contains(t, resp.Content, "Not delivered")
	var meta SendToRunResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &meta))
	assert.False(t, meta.Delivered)
}

// --- get_run / list_runs ---

func TestGetRun_ReportsStateWorkflowAndLastAssistantMessage(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	target := uuid.NewString()
	seedRun(t, repo, runSeed{id: target, user: runTestUser, title: "nightly audit", status: db.Paused()})
	seedMessage(t, repo, context.Background(), target, target, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "first draft")
	seedMessage(t, repo, context.Background(), target, target, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "found 3 issues")

	resp := callRunTool(t, NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM())), callerRC(callerID, "tc"), GetRunToolName, GetRunParams{RunID: target})
	require.False(t, resp.IsError, resp.Content)

	var detail RunDetail
	require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
	assert.Equal(t, target, detail.RunID)
	assert.Equal(t, "nightly audit", detail.Title)
	assert.Equal(t, "builtin://agent", detail.Workflow)
	assert.Equal(t, "paused", detail.State)
	assert.Equal(t, "found 3 issues", detail.LastMessage, "the LAST assistant message, not the first")
	assert.NotEmpty(t, detail.CreatedAt)
	assert.NotEmpty(t, detail.LastActiveAt)
}

// The last message of a run that ended on unanswered input is marked as an
// earlier one; a live run has yet to answer.
func TestGetRun_MarksAMessageFromBeforeTheLastInput(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)
	for _, tc := range []struct {
		status db.WorkflowStatus
		marked bool
	}{{db.Completed(), true}, {db.Paused(), false}} {
		target := uuid.NewString()
		seedRun(t, repo, runSeed{id: target, user: runTestUser, status: tc.status})
		seedMessage(t, repo, context.Background(), target, target, reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT, "an older answer")
		seedMessage(t, repo, context.Background(), target, target, reliantv1.MessageRole_MESSAGE_ROLE_USER, "the next order")
		resp := callRunTool(t, NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM())), callerRC(callerID, target), GetRunToolName, GetRunParams{RunID: target})
		require.False(t, resp.IsError, resp.Content)
		assert.Contains(t, resp.Content, "an older answer")
		assert.Equal(t, tc.marked, strings.Contains(resp.Content, unansweredNote), resp.Content)
	}
}

// The run that sent a message to a run that ended without reading it learns so
// here. While the run is live it may still read it.
func TestGetRun_ReportsMessagesFromOtherRunsLeftUnread(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	for _, tc := range []struct {
		name   string
		status db.WorkflowStatus
		sent   int
		want   int64
	}{
		{name: "failed", status: db.Failed(), sent: 2, want: 2},
		{name: "completed", status: db.Completed(), sent: 1, want: 1},
		{name: "running", status: db.Active(), sent: 1},
		{name: "failed, none sent", status: db.Failed()},
	} {
		target := uuid.NewString()
		seedRun(t, repo, runSeed{id: target, user: runTestUser, title: tc.name, status: tc.status})
		fromRun := core.WithMessageOrigin(context.Background(), core.MessageOrigin{ThreadID: callerID, Kind: core.AgentMessageKindRunMessage})
		for range tc.sent {
			_, err := messagewrite.Over(repo).SaveMessageToThread(fromRun, target, target, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "status?", nil, nil, nil)
			require.NoError(t, err, tc.name)
		}

		resp := callRunTool(t, NewGetRunTool(WithChats(repo), store.NewWorkflowExtStore(repo.ORM())), callerRC(callerID, "tc"), GetRunToolName, GetRunParams{RunID: target})
		require.False(t, resp.IsError, resp.Content)

		var detail RunDetail
		require.NoError(t, json.Unmarshal([]byte(resp.Metadata), &detail))
		assert.Equal(t, tc.want, detail.UnreadRunMessages, tc.name)
		line := fmt.Sprintf("Unread messages from other runs: %d.", tc.want)
		if tc.want > 0 {
			assert.Contains(t, resp.Content, line, tc.name)
		} else {
			assert.NotContains(t, resp.Content, "Unread messages", tc.name)
		}
	}
}

func TestListRuns_FiltersByStateAndReportsEachRunsRootState(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	ids := map[string]string{}
	for name, state := range map[string]db.WorkflowStatus{
		"running": db.Active(), "paused": db.Paused(), "completed": db.Completed(), "failed": db.Failed(),
	} {
		id := uuid.NewString()
		ids[name] = id
		seedRun(t, repo, runSeed{id: id, user: runTestUser, status: state})
	}

	resp := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc"), ListRunsToolName, ListRunsParams{State: "paused"})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, ids["paused"])
	for _, other := range []string{"running", "completed", "failed"} {
		assert.NotContains(t, resp.Content, ids[other], "state filter must exclude %s", other)
	}

	all := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc2"), ListRunsToolName, ListRunsParams{})
	for name, id := range ids {
		assert.Contains(t, all.Content, id, name)
	}
	assert.Contains(t, all.Content, "[failed]")
	assert.Contains(t, all.Content, "[completed]")

	// The structured half is what an invoke_tool node's data holds.
	var meta ListRunsResponseMetadata
	require.NoError(t, json.Unmarshal([]byte(all.Metadata), &meta))
	states := map[string]string{}
	for _, run := range meta.Runs {
		states[run.RunID] = run.State
	}
	assert.Equal(t, "failed", states[ids["failed"]])
	assert.Equal(t, "paused", states[ids["paused"]])

	bad := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc3"), ListRunsToolName, ListRunsParams{State: "bogus"})
	assert.True(t, bad.IsError)
}

// An agent's list_runs shows real runs; a builder test run is a scratch run
// from the workflow builder and is not offered to agents by default.
func TestListRuns_OmitsBuilderTestRuns(t *testing.T) {
	t.Parallel()
	repo, cleanup := setupTestDB(t)
	defer cleanup()
	callerID := newCaller(t, repo)

	realID, testID := uuid.NewString(), uuid.NewString()
	seedRun(t, repo, runSeed{id: realID, user: runTestUser, status: db.Completed()})
	seedRun(t, repo, runSeed{id: testID, user: runTestUser, status: db.Completed()})
	created, err := rowreads.Of(repo).CreateTriggerEvent(context.Background(), &core.TriggerEvent{
		ID: uuid.NewString(), UserID: runTestUser, Kind: core.TriggerEventKindBuilderTest, DedupeKey: testID,
		OccurredAt: time.Now().UTC(), Outcome: core.TriggerEventLaunched, ChatID: &testID,
	})
	require.NoError(t, err)
	require.True(t, created)

	resp := callRunTool(t, NewListRunsTool(WithChats(repo)), callerRC(callerID, "tc"), ListRunsToolName, ListRunsParams{})
	require.False(t, resp.IsError, resp.Content)
	assert.Contains(t, resp.Content, realID)
	assert.NotContains(t, resp.Content, testID)
}
