// Copyright (c) 2025 Reliant Labs
package agentruns

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/rowreads"

	"github.com/reliant-labs/reliant/internal/daemonplacement"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/capacitywake"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
)

// --- unit: what the adapter asks the launcher for ---

type fakeLauncher struct {
	event launch.Event
	spec  launch.Spec
	res   *launch.Result
	err   error
}

func (f *fakeLauncher) Launch(_ context.Context, ev launch.Event, spec launch.Spec) (*launch.Result, error) {
	f.event, f.spec = ev, spec
	return f.res, f.err
}

// A run started by an unattended run gets that run's own session, never one
// another run of the owner left in this process.
func TestStartRun_CarriesOnlyTheCallersOwnSession(t *testing.T) {
	owner := uuid.NewString()
	auth.SetUserJWT(owner, "left-by-another-run")
	t.Cleanup(func() { auth.SetUserJWT(owner, "") })
	for name, tc := range map[string]struct {
		ctx  context.Context
		want string
	}{
		"unattended, none": {auth.WithRunSession(context.Background(), owner, ""), ""},
		"unattended, own":  {auth.WithRunSession(context.Background(), owner, "its-own"), "its-own"},
		"attended":         {context.Background(), "left-by-another-run"},
	} {
		t.Run(name, func(t *testing.T) {
			launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
			_, err := New(launcher, nil).StartRun(tc.ctx, tools.StartRunRequest{
				OwnerUserID: owner, ProjectID: "proj", Workflow: "builtin://agent", Message: "do it", DedupeKey: "parent:toolu_s"})
			require.NoError(t, err)
			assert.Equal(t, tc.want, launcher.spec.UserJWT)
		})
	}
}

func TestStartRun_CarriesNoMachineIntoTheLaunch(t *testing.T) {
	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
	_, err := New(launcher, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent", Message: "do it",
		DedupeKey: "parent:toolu_nm", NoMachine: true,
	})
	require.NoError(t, err)
	assert.True(t, launcher.spec.NoMachine, "a run started from a no-machine chat has no machine")
}

func TestStartRun_CarriesTheEndUserIntoTheLaunch(t *testing.T) {
	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
	req := tools.StartRunRequest{
		OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent", Message: "do it",
		DedupeKey: "parent:toolu_eu",
	}
	_, err := New(launcher, nil).StartRun(context.Background(), req)
	require.NoError(t, err)
	assert.Nil(t, launcher.spec.EndUserID, "a run of no end user names none")
	assert.Nil(t, launcher.spec.EngineAppID)

	req.EndUserID, req.EngineAppID = "eu-a", "owner"
	_, err = New(launcher, nil).StartRun(context.Background(), req)
	require.NoError(t, err)
	require.NotNil(t, launcher.spec.EndUserID)
	assert.Equal(t, "eu-a", *launcher.spec.EndUserID)
	require.NotNil(t, launcher.spec.EngineAppID)
	assert.Equal(t, "owner", *launcher.spec.EngineAppID)
}

func TestStartRun_MarksARunStartedFromAnEndUsersRun(t *testing.T) {
	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}}}
	req := tools.StartRunRequest{OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent", Message: "do it", ParentChatID: "p", DedupeKey: "p:1"}
	_, err := New(launcher, nil).StartRun(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"parent_chat_id": "p"}, launcher.event.Payload)

	// An end user named without the mark is not written.
	req.EndUserRunOf = "eu-a"
	_, err = New(launcher, nil).StartRun(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"parent_chat_id": "p"}, launcher.event.Payload)

	req.EndUserRun = true
	_, err = New(launcher, nil).StartRun(context.Background(), req)
	require.NoError(t, err)
	assert.Equal(t, true, launcher.event.Payload["end_user_run"])
	assert.Equal(t, "eu-a", launcher.event.Payload["end_user_run_of"])
	assert.Equal(t, "p", launcher.event.Payload["parent_chat_id"])
}

// machineRows is a daemonchoice.Reader over fixed rows.
type machineRows struct {
	daemons  map[string]*db.Daemon
	installs []*core.ProjectDaemon
}

func (m machineRows) GetDaemon(_ context.Context, id string) (*db.Daemon, error) {
	if d, ok := m.daemons[id]; ok {
		return d, nil
	}
	return nil, errors.New("not found")
}

func (m machineRows) ListProjectDaemonsForProject(context.Context, string) ([]*core.ProjectDaemon, error) {
	return m.installs, nil
}

// start_run's machine_id places the run on the named machine once it passes
// the check StartChat applies to a chosen daemon; anything else is refused
// before the launcher is called.
func TestStartRun_PlacesTheRunOnANamedMachine(t *testing.T) {
	rows := machineRows{
		daemons: map[string]*db.Daemon{
			"ovh-build-1": {ID: "ovh-build-1", UserID: "owner"},
			"no-project":  {ID: "no-project", UserID: "owner"},
			"theirs":      {ID: "theirs", UserID: "someone-else"},
		},
		installs: []*core.ProjectDaemon{
			{ProjectID: "proj", DaemonID: "ovh-build-1", InstallState: core.ProjectInstallInstalled},
			{ProjectID: "proj", DaemonID: "cicd", InstallState: core.ProjectInstallInstalled},
		},
	}
	req := func(machine string) tools.StartRunRequest {
		return tools.StartRunRequest{OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent",
			Message: "do it", DedupeKey: "parent:toolu_m", DaemonID: "cicd", MachineID: machine}
	}

	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
	_, err := New(launcher, nil).WithMachines(rows).StartRun(context.Background(), req("ovh-build-1"))
	require.NoError(t, err)
	assert.Equal(t, "ovh-build-1", launcher.spec.DaemonID, "the named machine replaces the caller's")

	launcher = &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
	_, err = New(launcher, nil).WithMachines(rows).StartRun(context.Background(), req(""))
	require.NoError(t, err)
	assert.Equal(t, "cicd", launcher.spec.DaemonID, "no machine_id keeps the caller's machine")

	for name, tc := range map[string]struct {
		runs    *Runs
		machine string
		want    string
	}{
		"another user's machine":        {New(&fakeLauncher{}, nil).WithMachines(rows), "theirs", "not_found"},
		"a machine without the project": {New(&fakeLauncher{}, nil).WithMachines(rows), "no-project", "not installed"},
		"no machine reader wired":       {New(&fakeLauncher{}, nil), "ovh-build-1", "omit machine_id"},
		"an unknown machine":            {New(&fakeLauncher{}, nil).WithMachines(rows), "nope", "not_found"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tc.runs.StartRun(context.Background(), req(tc.machine))
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, tc.runs.launcher.(*fakeLauncher).spec.OwnerUserID, "the launcher is never called")
		})
	}

	noMachine := req("ovh-build-1")
	noMachine.DaemonID, noMachine.NoMachine = "", true
	_, err = New(&fakeLauncher{}, nil).WithMachines(rows).StartRun(context.Background(), noMachine)
	require.Error(t, err, "a run from a chat with no machine cannot name one")
}

func TestStartRun_LaunchesNotUnattendedWithAgentStartRunEvent(t *testing.T) {
	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
	runs := New(launcher, nil)

	started, err := runs.StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent", Message: "do it",
		Inputs: map[string]any{"n": 3, "flag": true}, Presets: map[string]string{"model": "fast"},
		Title: "named", ParentChatID: "parent", DedupeKey: "parent:toolu_1", DaemonID: "daemon-7",
	})
	require.NoError(t, err)
	assert.Equal(t, tools.StartedRun{ChatID: "new-chat", RunID: "run-1"}, started)

	assert.False(t, launcher.spec.Unattended,
		"the run belongs to a human who can watch and answer it; unattended is a trigger concept")
	assert.Equal(t, "owner", launcher.spec.OwnerUserID)
	assert.Equal(t, "proj", launcher.spec.ProjectID)
	assert.Equal(t, "daemon-7", launcher.spec.DaemonID, "the run is pinned to the daemon the caller named, as triggers do")
	assert.Equal(t, "builtin://agent", launcher.spec.Workflow)
	assert.Equal(t, map[string]string{"model": "fast"}, launcher.spec.Presets)
	require.NotNil(t, launcher.spec.Title)
	assert.Equal(t, "named", *launcher.spec.Title)
	assert.False(t, launcher.spec.GenerateTitle, "an explicit title is not regenerated")
	assert.Empty(t, launcher.spec.ChatID, "a NEW chat is created, never an existing one started")
	require.Len(t, launcher.spec.Messages, 1)
	assert.Equal(t, reliantv1.MessageRole_MESSAGE_ROLE_USER, launcher.spec.Messages[0].Role)
	assert.Equal(t, "do it", launcher.spec.Messages[0].Content)
	assert.EqualValues(t, 3, launcher.spec.Params["n"].GetNumberValue())
	assert.True(t, launcher.spec.Params["flag"].GetBoolValue())

	assert.Equal(t, core.TriggerEventKindAgentStartRun, launcher.event.Kind)
	assert.Equal(t, "parent:toolu_1", launcher.event.DedupeKey)
	assert.Equal(t, "parent", launcher.event.Payload["parent_chat_id"])
	assert.False(t, launcher.event.OccurredAt.IsZero())
}

// With no title the run is named for its workflow and the message's first
// line, never generated: a title made from "Run the cicd-probe workflow …"
// read "Run CICD Probe Workflow" on every copy.
func TestStartRun_TitlesItByWorkflowAndSubjectWhenNoneIsGiven(t *testing.T) {
	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "c"}}}
	_, err := New(launcher, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "o", ProjectID: "p", Workflow: "project://cicd-probe", Message: "inventory the machine\nthen report", DedupeKey: "k",
	})
	require.NoError(t, err)
	assert.False(t, launcher.spec.GenerateTitle)
	require.NotNil(t, launcher.spec.Title)
	assert.Equal(t, "cicd-probe · inventory the machine", *launcher.spec.Title)
}

func TestStartRun_AlreadyLaunchedAttachesInsteadOfFailing(t *testing.T) {
	launcher := &fakeLauncher{err: &launch.AlreadyLaunchedError{ChatID: "existing"}}
	started, err := New(launcher, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "o", ProjectID: "p", Workflow: "w", Message: "m", DedupeKey: "k",
	})
	require.NoError(t, err)
	assert.Equal(t, "existing", started.ChatID)
	assert.True(t, started.AlreadyStarted)
}

func TestStartRun_OfADeletedRunIsRefused(t *testing.T) {
	launcher := &fakeLauncher{err: &launch.AlreadyLaunchedError{ChatID: "gone", ChatDeleted: true}}
	_, err := New(launcher, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "o", ProjectID: "p", Workflow: "w", Message: "m", DedupeKey: "k",
	})
	require.ErrorIs(t, err, tools.ErrStartedRunDeleted)
}

func TestStartRun_PropagatesLaunchFailures(t *testing.T) {
	boom := &launch.ValidationError{Reason: "workflow \"nope\" not found"}
	_, err := New(&fakeLauncher{err: boom}, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "o", ProjectID: "p", Workflow: "nope", Message: "m", DedupeKey: "k",
	})
	require.Error(t, err)
	assert.ErrorIs(t, err, boom)
}

func TestStartRun_RejectsInputsThatCannotBeRepresented(t *testing.T) {
	_, err := New(&fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "c"}}}, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "o", ProjectID: "p", Workflow: "w", Message: "m", DedupeKey: "k",
		Inputs: map[string]any{"bad": make(chan int)},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad")
}

func TestAdapterWithoutDependenciesFailsInsteadOfPanicking(t *testing.T) {
	runs := New(nil, nil)
	ctx := context.Background()
	_, err := runs.StartRun(ctx, tools.StartRunRequest{})
	assert.Error(t, err)
	assert.Error(t, runs.PauseRun(ctx, "u", "c"))
	_, err = runs.ResumeRun(ctx, "u", "c")
	assert.Error(t, err)
	assert.Error(t, runs.CancelRun(ctx, "u", "c"))
	_, err = runs.DeliverToRun(ctx, "u", "c", "", "m", tools.RunSender{})
	assert.Error(t, err)
}

// --- unit: lifecycle and messaging run as the run's owner ---

type fakeRunAPI struct {
	mu       sync.Mutex
	calls    []string
	userSeen string
	resume   *reliantv1.ResumeRunResponse
	signal   *reliantv1.SignalRunResponse
	signaled *reliantv1.SignalRunRequest
	// signalHeader, when set, is the NotDeliveredHeader SignalRun answers with.
	signalHeader string
	// originSeen is the message origin SignalRun was called under.
	originSeen db.MessageOrigin
	// byRunSeen is whether the last call was marked as a run's resume.
	byRunSeen bool
	// personSeen is whether SignalRun would take its caller for a person.
	personSeen bool
	err        error
}

func (f *fakeRunAPI) record(ctx context.Context, call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	f.userSeen, _ = auth.GetUserIDFromContext(ctx)
	f.byRunSeen = capacitywake.ResumedByRun(ctx)
}

func (f *fakeRunAPI) PauseRun(ctx context.Context, r *connect.Request[reliantv1.PauseRunRequest]) (*connect.Response[reliantv1.PauseRunResponse], error) {
	f.record(ctx, "pause:"+r.Msg.RunId)
	return connect.NewResponse(&reliantv1.PauseRunResponse{Success: true}), f.err
}

func (f *fakeRunAPI) ResumeRun(ctx context.Context, r *connect.Request[reliantv1.ResumeRunRequest]) (*connect.Response[reliantv1.ResumeRunResponse], error) {
	f.record(ctx, "resume:"+r.Msg.RunId)
	return connect.NewResponse(f.resume), f.err
}

func (f *fakeRunAPI) CancelRun(ctx context.Context, r *connect.Request[reliantv1.CancelRunRequest]) (*connect.Response[reliantv1.CancelRunResponse], error) {
	f.record(ctx, "cancel:"+r.Msg.RunId)
	return connect.NewResponse(&reliantv1.CancelRunResponse{Success: true}), f.err
}

func (f *fakeRunAPI) SignalRun(ctx context.Context, r *connect.Request[reliantv1.SignalRunRequest]) (*connect.Response[reliantv1.SignalRunResponse], error) {
	f.record(ctx, "signal:"+r.Msg.RunId)
	f.signaled = r.Msg
	f.originSeen, _ = db.MessageOriginFrom(ctx)
	f.personSeen = auth.RequirePerson(ctx, "send this") == nil
	resp := connect.NewResponse(f.signal)
	if f.signalHeader != "" {
		resp.Header().Set(errreason.NotDeliveredHeader, f.signalHeader)
	}
	return resp, f.err
}

func TestLifecycleCallsRunServiceAsTheOwner(t *testing.T) {
	api := &fakeRunAPI{resume: &reliantv1.ResumeRunResponse{Success: true, Message: "ok"}}
	runs := New(nil, api)
	ctx := context.Background()

	require.NoError(t, runs.PauseRun(ctx, "owner-1", "chat-a"))
	assert.False(t, api.byRunSeen)
	assert.Equal(t, "owner-1", api.userSeen, "RunService authorizes from the context, so the call must carry the owner")

	result, err := runs.ResumeRun(ctx, "owner-2", "chat-b")
	require.NoError(t, err)
	assert.Equal(t, tools.RunResumeResult{Resumed: true, Detail: "ok"}, result)
	assert.Equal(t, "owner-2", api.userSeen)
	assert.True(t, api.byRunSeen, "the resume says a run asked, not a person")

	require.NoError(t, runs.CancelRun(ctx, "owner-3", "chat-c"))
	assert.Equal(t, "owner-3", api.userSeen)
	assert.False(t, api.byRunSeen)

	assert.Equal(t, []string{"pause:chat-a", "resume:chat-b", "cancel:chat-c"}, api.calls)
}

func TestResumeReportsAnUnservedResumeAsNotResumed(t *testing.T) {
	api := &fakeRunAPI{resume: &reliantv1.ResumeRunResponse{Success: false, Message: "session interrupted"}}
	result, err := New(nil, api).ResumeRun(context.Background(), "o", "c")
	require.NoError(t, err)
	assert.False(t, result.Resumed)
	assert.Equal(t, "session interrupted", result.Detail)
}

func TestLifecycleSurfacesServiceErrors(t *testing.T) {
	api := &fakeRunAPI{err: errors.New("temporal down"), resume: &reliantv1.ResumeRunResponse{}}
	runs := New(nil, api)
	assert.ErrorContains(t, runs.PauseRun(context.Background(), "o", "c"), "temporal down")
	_, err := runs.ResumeRun(context.Background(), "o", "c")
	assert.ErrorContains(t, err, "temporal down")
	assert.ErrorContains(t, runs.CancelRun(context.Background(), "o", "c"), "temporal down")
}

func TestDeliverToRunUsesSignalRunSemantics(t *testing.T) {
	api := &fakeRunAPI{signal: &reliantv1.SignalRunResponse{Delivered: true, MessageIds: []string{"m-1"}}}
	delivery, err := New(nil, api).DeliverToRun(context.Background(), "owner", "chat-x", "", "hello",
		tools.RunSender{ThreadID: "sender-run", Subject: "status"})
	require.NoError(t, err)
	assert.Equal(t, tools.RunDelivery{Delivered: true, MessageID: "m-1"}, delivery)
	assert.Equal(t, "owner", api.userSeen)
	assert.Equal(t, db.MessageOrigin{
		ThreadID: "sender-run",
		Kind:     core.AgentMessageKindRunMessage,
		Subject:  "status",
	}, api.originSeen, "SignalRun saves the message as the sending run's, not the owner's")
	assert.False(t, api.personSeen, "the message is not the owner's turn, so an automation's chat stays unattended")
	require.Len(t, api.signaled.Messages, 1)
	assert.Equal(t, reliantv1.MessageRole_MESSAGE_ROLE_USER, api.signaled.Messages[0].Role)
	assert.Equal(t, "hello", api.signaled.Messages[0].Content)

	api.signal = &reliantv1.SignalRunResponse{Delivered: false}
	delivery, err = New(nil, api).DeliverToRun(context.Background(), "owner", "chat-x", "", "hello", tools.RunSender{ThreadID: "sender-run"})
	require.NoError(t, err)
	assert.False(t, delivery.Delivered, "SignalRun reports a non-live run as delivered=false, never an error")
	assert.Empty(t, delivery.NotDeliveredReason, "a run that was not live carries no reason")
}

type stoppedAgentsFunc func(ctx context.Context, chatID string) ([]*core.StoppedSpawnAgent, error)

func (f stoppedAgentsFunc) ListStoppedSpawnAgents(ctx context.Context, chatID string) ([]*core.StoppedSpawnAgent, error) {
	return f(ctx, chatID)
}

// The receipt counts the sub-agents the message left stopped. A read that
// fails does not turn a delivery into a failure.
func TestDeliverToRunCountsTheStoppedSubAgents(t *testing.T) {
	api := &fakeRunAPI{signal: &reliantv1.SignalRunResponse{Delivered: true}}
	deliver := func(stopped stoppedAgentsFunc) tools.RunDelivery {
		delivery, err := New(nil, api).WithStoppedAgents(stopped).DeliverToRun(context.Background(), "owner", "chat-x", "", "hello", tools.RunSender{ThreadID: "sender-run"})
		require.NoError(t, err)
		return delivery
	}
	two := func(_ context.Context, chatID string) ([]*core.StoppedSpawnAgent, error) {
		assert.Equal(t, "chat-x", chatID)
		return []*core.StoppedSpawnAgent{{}, {}}, nil
	}
	assert.Equal(t, 2, deliver(two).StoppedSubAgents)

	failed := deliver(func(context.Context, string) ([]*core.StoppedSpawnAgent, error) {
		return nil, errors.New("database away")
	})
	assert.True(t, failed.Delivered)
	assert.Zero(t, failed.StoppedSubAgents)

	api.signal = &reliantv1.SignalRunResponse{Delivered: false}
	assert.Zero(t, deliver(two).StoppedSubAgents, "nothing was delivered, so there is no receipt to add to")
}

// The target thread reaches SignalRun, and a live run with no agent running
// reports why it took nothing (SignalRunResponse.not_delivered_reason).
func TestDeliverToRunCarriesTheTargetAndTheNotDeliveredReason(t *testing.T) {
	api := &fakeRunAPI{signal: &reliantv1.SignalRunResponse{
		Delivered:          false,
		NotDeliveredReason: errreason.RunNoListeningAgent,
	}, signalHeader: "header_reason"}
	delivery, err := New(nil, api).DeliverToRun(context.Background(), "owner", "chat-x", "implement", "hello", tools.RunSender{ThreadID: "sender-run"})
	require.NoError(t, err)
	assert.Equal(t, "implement", api.signaled.Thread)
	assert.False(t, delivery.Delivered)
	assert.Equal(t, errreason.RunNoListeningAgent, delivery.NotDeliveredReason, "the field wins over the header")
}

// A server older than not_delivered_reason sends the reason only in
// errreason.NotDeliveredHeader; the reader falls back to it.
func TestDeliverToRunFallsBackToTheNotDeliveredHeader(t *testing.T) {
	api := &fakeRunAPI{signal: &reliantv1.SignalRunResponse{Delivered: false}, signalHeader: errreason.RunNoListeningAgent}
	delivery, err := New(nil, api).DeliverToRun(context.Background(), "owner", "chat-x", "", "hello", tools.RunSender{ThreadID: "sender-run"})
	require.NoError(t, err)
	assert.False(t, delivery.Delivered)
	assert.Equal(t, errreason.RunNoListeningAgent, delivery.NotDeliveredReason)
}

// --- integration: through the real launcher and the real database ---

type recordingStarter struct {
	mu    sync.Mutex
	calls []client.StartWorkflowOptions
	input []v2.WorkflowInput
}

type fakeRun struct {
	client.WorkflowRun
	id, runID string
}

func (r *fakeRun) GetID() string    { return r.id }
func (r *fakeRun) GetRunID() string { return r.runID }

func (s *recordingStarter) ExecuteWorkflow(_ context.Context, opts client.StartWorkflowOptions, _ interface{}, args ...interface{}) (client.WorkflowRun, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, opts)
	if in, ok := args[0].(v2.WorkflowInput); ok {
		s.input = append(s.input, in)
	}
	return &fakeRun{id: opts.ID, runID: "run-" + opts.ID}, nil
}

type noopRecorder struct{}

func (noopRecorder) RecordRun(context.Context, string, string, string) {}

func TestStartRunThroughTheRealLauncherRecordsLineageAndIsIdempotent(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	t.Cleanup(cleanup)
	ctx := context.Background()
	now := time.Now().UTC()

	const owner = "agentruns-owner"
	projectID := "agentruns-project-" + uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{
		ID: projectID, UserID: owner, Name: "P", Path: t.TempDir(), CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	require.NoError(t, rowreads.Of(repo).CreateWorktree(ctx, &db.Worktree{
		ID: uuid.NewString(), Name: "main", Path: t.TempDir(), Branch: "main", BaseBranch: "main", ProjectID: projectID,
		Status: int32(reliantv1.WorktreeStatus_WORKTREE_STATUS_ACTIVE), IsMain: true,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	// The calling chat: the parent the new run's lineage should name.
	parentID := uuid.NewString()
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{
		ID: parentID, Title: "parent", ProjectID: projectID, UserID: owner,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))

	starter := &recordingStarter{}
	runs := New(launch.New(launch.Deps{Store: catalogpintest.Repo(t, repo), Locks: locks.NewFromORM(repo.ORM()), Messages: messagewrite.Over(repo), Chats: store.NewChatsWithActivityExtStore(repo.ORM()), Workflows: store.NewWorkflowExtStore(repo.ORM()), Worktrees: store.NewWorktreeExtStore(repo.ORM()), Installs: daemonplacement.NewRecords(repo.ORM()), ProjectRows: store.NewProjectExtStore(repo.ORM()), TriggerEvents: store.NewTriggerEventExtStore(repo.ORM()), Projects: projectaccess.NewFromORM(repo.ORM()), Selections: store.NewChatSelectionExtStore(repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(repo), Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM())}), Temporal: starter, Runs: noopRecorder{}, TaskQueue: "test-queue"}), nil)

	req := tools.StartRunRequest{
		OwnerUserID: owner, ProjectID: projectID, Workflow: "builtin://agent",
		Message: "audit the repo", Title: "audit", ParentChatID: parentID,
		DedupeKey: parentID + ":toolu_abc",
		Inputs:    map[string]any{"model": map[string]any{"id": "mock"}},
	}
	first, err := runs.StartRun(ctx, req)
	require.NoError(t, err)
	require.NotEmpty(t, first.ChatID)
	assert.False(t, first.AlreadyStarted)

	// The run is the OWNER's, not unattended, and Temporal was started once.
	chat, err := store.GetChat(ctx, repo.ORM(), first.ChatID)
	require.NoError(t, err)
	assert.Equal(t, owner, chat.UserID)
	assert.Equal(t, core.ChatOriginAgent, chat.Origin, "an agent's run lists in Runs, not the chat list")
	assert.False(t, chat.ListInSidebar)
	require.Len(t, starter.input, 1)
	_, unattended := starter.input[0].Inputs[v2.InputKeyUnattended]
	assert.False(t, unattended, "an agent-started run must not be marked unattended")

	// The launch left an agent.start_run event naming the parent.
	event, err := store.GetTriggerEventByChat(ctx, repo.ORM(), core.TriggerEventKindAgentStartRun, first.ChatID)
	require.NoError(t, err)
	assert.Equal(t, parentID, event.Payload["parent_chat_id"])
	assert.Equal(t, parentID+":toolu_abc", event.DedupeKey)
	assert.Equal(t, core.TriggerEventLaunched, event.Outcome)

	// Re-launching the same tool call attaches to the same chat; no second
	// chat, no second Temporal start.
	again, err := runs.StartRun(ctx, req)
	require.NoError(t, err)
	assert.Equal(t, first.ChatID, again.ChatID)
	assert.True(t, again.AlreadyStarted)
	assert.Len(t, starter.calls, 1, "a retried start must not start Temporal twice")

	// The new run counts toward the live cap until it finishes.
	live, err := store.CountLiveLaunchedRuns(ctx, repo.ORM(), owner, core.TriggerEventKindAgentStartRun)
	require.NoError(t, err)
	assert.Equal(t, 1, live)

	// Once its chat is deleted for good, the same call starts nothing.
	require.NoError(t, store.RemoveChat(ctx, repo.ORM(), first.ChatID))
	_, err = runs.StartRun(ctx, req)
	require.ErrorIs(t, err, tools.ErrStartedRunDeleted)
	assert.Len(t, starter.calls, 1)
}

// An agent-started run launches in its calling chat's org, so it spends that
// org's money and cannot land in another org's project.
func TestStartRun_CarriesTheCallersOrgIntoTheLaunch(t *testing.T) {
	launcher := &fakeLauncher{res: &launch.Result{Chat: &db.Chat{ID: "new-chat"}, RunID: "run-1"}}
	_, err := New(launcher, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent", Message: "go", OrgID: "acme",
	})
	require.NoError(t, err)
	assert.Equal(t, "acme", launcher.spec.OrgID)
}

// A launch that failed for a reason of the server's is reported by what was not
// done, never by what the database said: start_run quotes it to the model.
func TestStartRun_AFailedLaunchDoesNotQuoteTheDatabase(t *testing.T) {
	down := errors.New("dial tcp db-host:5432: connection refused")
	launcher := &fakeLauncher{err: &launch.InternalError{Reason: "failed to look up workflow", Err: down}}
	_, err := New(launcher, nil).StartRun(context.Background(), tools.StartRunRequest{
		OwnerUserID: "owner", ProjectID: "proj", Workflow: "builtin://agent", Message: "do it", ParentChatID: "p", DedupeKey: "p:1"})
	require.EqualError(t, err, "failed to look up workflow")
	require.ErrorIs(t, err, down)
	require.ErrorIs(t, err, launch.ErrInternal)
}
