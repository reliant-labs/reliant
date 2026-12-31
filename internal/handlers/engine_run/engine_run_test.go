package engine_run_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/gen/reliant/engine/v1/enginev1connect"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/engineadmission"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

const (
	appUser = "test-user" // testkit's default principal: the app's service account
	orgA    = "org-a"
	orgB    = "org-b"
)

// fixture is an EngineRunService whose seam (reliant.v1's RunService), record
// store and event log are in-memory fakes, acting in org actingOrg, with
// Engine granted to the orgs in entitled.
type fixture struct {
	runs    *engine_run.MockRuns
	records *engine_run.MockRecords
	events  *engine_run.MockEvents
	orgs    *engine_run.MockOrgResolver
	gate    *featuregate.MockGate
	// endUsers resolves an app's end user id to "eu-<id>".
	endUsers *engine_run.MockEndUsers
	// admission admits every org unless a test says otherwise.
	admission *engine_run.MockAdmission
	// catalog resolves every ref to its own name, version 1, pinned
	// "published:<ref>", needing no machine, unless a test says otherwise.
	catalog *engine_run.MockCatalog
	// appProjects returns the app project "app-project-<user>".
	appProjects *engine_run.MockAppProjects

	mu sync.Mutex
	// v1 is the runs the seam answers for (the caller owns them); recs the
	// engine_runs rows by run id; log each run's event log.
	v1   map[string]*reliantv1.Run
	recs map[string]store.EngineRunView
	log  map[string][]core.RunLogEvent
	// startedFor is the end-user principal each started run's chat was
	// attributed to (runstart.Options.EndUserID).
	startedFor map[string]string
	// startedWith is each started run's request and options, as the seam
	// received them.
	startedWith map[string]startCall
}

// startCall is one start the seam received.
type startCall struct {
	msg  *reliantv1.StartRunRequest
	opts runstart.Options
}

func newFixture(t *testing.T, actingOrg string, entitled ...string) *fixture {
	t.Helper()
	f := &fixture{
		v1:          map[string]*reliantv1.Run{},
		recs:        map[string]store.EngineRunView{},
		log:         map[string][]core.RunLogEvent{},
		startedFor:  map[string]string{},
		startedWith: map[string]startCall{},
	}
	f.catalog = &engine_run.MockCatalog{ResolveFunc: func(_ context.Context, _, _, ref string) (*workflowcatalog.Resolved, error) {
		return &workflowcatalog.Resolved{Name: ref, Version: 1, RootRef: ref, CatalogPin: "published:" + ref}, nil
	}}
	f.appProjects = &engine_run.MockAppProjects{EnsureEngineAppProjectFunc: func(_ context.Context, user, org string) (*core.Project, error) {
		return &core.Project{ID: "app-project-" + user, UserID: user, OrgID: &org}, nil
	}}
	f.endUsers = &engine_run.MockEndUsers{ResolveFunc: func(_ context.Context, org, ext string) (*core.EndUser, error) {
		return &core.EndUser{ID: "eu-" + ext, OrgID: org, ExternalID: ext}, nil
	}}
	f.orgs = &engine_run.MockOrgResolver{ActingOrgFunc: func(context.Context, string, string) (string, error) {
		return actingOrg, nil
	}}
	f.gate = &featuregate.MockGate{AllowedFunc: func(_ context.Context, feat featuregate.Feature, user, org string) (bool, error) {
		return feat == featuregate.Engine && user == appUser && slices.Contains(entitled, org), nil
	}}
	f.admission = &engine_run.MockAdmission{AdmitFunc: func(context.Context, string) error { return nil }}
	n := 0
	f.runs = &engine_run.MockRuns{
		// Every start here is a new one, so it asks opts.Admit first, as
		// reliant.v1's RunService.Start does.
		StartFunc: func(ctx context.Context, msg *reliantv1.StartRunRequest, opts runstart.Options) (*reliantv1.Run, error) {
			if opts.Admit != nil {
				if err := opts.Admit(ctx); err != nil {
					return nil, err
				}
			}
			if opts.Prepare != nil {
				prepared, workflow, err := opts.Prepare(ctx, opts)
				if err != nil {
					return nil, err
				}
				opts = prepared
				msg = proto.Clone(msg).(*reliantv1.StartRunRequest)
				msg.Workflow = workflow
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			n++
			r := &reliantv1.Run{
				Id: fmt.Sprintf("run-%d", n), WorkflowName: msg.GetWorkflow(),
				State: reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, CreatedAtMs: time.Date(2026, 12, 1, 0, 0, n, 0, time.UTC).UnixMilli(),
			}
			f.v1[r.Id] = r
			f.startedFor[r.Id] = opts.EndUserID
			f.startedWith[r.Id] = startCall{msg: msg, opts: opts}
			return r, nil
		},
		GetRunFunc: func(_ context.Context, req *connect.Request[reliantv1.GetRunRequest]) (*connect.Response[reliantv1.GetRunResponse], error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			r, ok := f.v1[req.Msg.GetRunId()]
			if !ok {
				return nil, svcerr.NotFound("run")
			}
			return connect.NewResponse(&reliantv1.GetRunResponse{Run: proto.Clone(r).(*reliantv1.Run)}), nil
		},
		CancelRunFunc: func(_ context.Context, req *connect.Request[reliantv1.CancelRunRequest]) (*connect.Response[reliantv1.CancelRunResponse], error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			r := f.v1[req.Msg.GetRunId()]
			r.State, r.StopReason = reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED, reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_CANCELLED
			return connect.NewResponse(&reliantv1.CancelRunResponse{Success: true}), nil
		},
	}
	f.records = &engine_run.MockRecords{
		RecordEngineRunFunc: func(_ context.Context, r store.EngineRun) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if _, ok := f.recs[r.RunID]; !ok {
				f.recs[r.RunID] = store.EngineRunView{EngineRun: r, Status: store.EngineRunRunning}
			}
			return nil
		},
		GetEngineRunFunc: func(_ context.Context, id string) (store.EngineRunView, bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			v, ok := f.recs[id]
			return v, ok, nil
		},
		ListEngineRunsFunc: func(_ context.Context, flt store.EngineRunFilters) ([]store.EngineRunView, bool, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			var out []store.EngineRunView
			for _, v := range f.recs {
				if v.UserID == flt.UserID && v.OrgID == flt.OrgID &&
					(flt.EndUser == nil || v.EndUser == *flt.EndUser) && (flt.EndUserID == nil || v.EndUserID == *flt.EndUserID) {
					out = append(out, v)
				}
			}
			return out, false, nil
		},
	}
	f.events = &engine_run.MockEvents{EventsFunc: func(_ context.Context, _, runID string, after int64, limit int) ([]core.RunLogEvent, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var out []core.RunLogEvent
		for _, e := range f.log[runID] {
			if e.Seq > after && len(out) < limit {
				out = append(out, e)
			}
		}
		return out, nil
	}}
	return f
}

func (f *fixture) deps() engine_run.Deps {
	return engine_run.Deps{Logger: slog.Default(), Config: &config.Config{}, Runs: f.runs, Records: f.records, Events: f.events, Gate: f.gate, Admission: f.admission, Orgs: f.orgs, EndUsers: f.endUsers, Catalog: f.catalog, AppProjects: f.appProjects}
}

func (f *fixture) client(t *testing.T) enginev1connect.EngineRunServiceClient {
	t.Helper()
	_, c := engine_run.NewTestEngineRunServer(t, engine_run.WithEngineRunDeps(f.deps()))
	return c
}

// seedRun is a run the caller owns, recorded by Engine in org.
func (f *fixture) seedRun(id, org string, state reliantv1.WorkflowState, events ...core.RunLogEventType) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.v1[id] = &reliantv1.Run{Id: id, WorkflowName: "wf", State: state, CreatedAtMs: 1}
	f.recs[id] = store.EngineRunView{EngineRun: store.EngineRun{RunID: id, UserID: appUser, OrgID: org, Workflow: "wf", Metadata: map[string]string{}}}
	for i, typ := range events {
		f.log[id] = append(f.log[id], core.RunLogEvent{RunID: id, Seq: int64(i + 1), Type: typ, Version: 1, WorkflowID: id, Payload: []byte(`{"n":` + fmt.Sprint(i+1) + `}`)})
	}
}

// call is one rpc of EngineRunService driven through the client: a stream is
// read to its end.
type call func(context.Context, enginev1connect.EngineRunServiceClient) error

var calls = map[string]call{
	"StartRun": func(ctx context.Context, c enginev1connect.EngineRunServiceClient) error {
		_, err := c.StartRun(ctx, connect.NewRequest(&pb.StartRunRequest{Workflow: "wf"}))
		return err
	},
	"GetRun": func(ctx context.Context, c enginev1connect.EngineRunServiceClient) error {
		_, err := c.GetRun(ctx, connect.NewRequest(&pb.GetRunRequest{RunId: "seeded"}))
		return err
	},
	"ListRuns": func(ctx context.Context, c enginev1connect.EngineRunServiceClient) error {
		_, err := c.ListRuns(ctx, connect.NewRequest(&pb.ListRunsRequest{}))
		return err
	},
	"CancelRun": func(ctx context.Context, c enginev1connect.EngineRunServiceClient) error {
		_, err := c.CancelRun(ctx, connect.NewRequest(&pb.CancelRunRequest{RunId: "seeded"}))
		return err
	},
	"StreamRunEvents": func(ctx context.Context, c enginev1connect.EngineRunServiceClient) error {
		s, err := c.StreamRunEvents(ctx, connect.NewRequest(&pb.StreamRunEventsRequest{RunId: "seeded"}))
		if err != nil {
			return err
		}
		for s.Receive() {
		}
		return s.Err()
	},
}

// methods is every rpc EngineRunService declares.
func methods(t *testing.T) []string {
	t.Helper()
	sd := pb.File_reliant_engine_v1_run_proto.Services().ByName("EngineRunService")
	require.NotNil(t, sd)
	var out []string
	for i := 0; i < sd.Methods().Len(); i++ {
		out = append(out, string(sd.Methods().Get(i).Name()))
	}
	return out
}

func reasonOf(err error) string {
	if r, ok := svcerr.ReasonOf(err); ok {
		return r
	}
	var ce *connect.Error
	if errors.As(err, &ce) {
		return ce.Meta().Get(svcerr.ReasonHeader)
	}
	return ""
}

// The Engine switch is off unless control-plane granted the org Engine, and
// then every rpc is refused, with engine_not_enabled, before anything is read
// or started.
func TestEngineIsOffByDefaultAndRefusesEveryRPC(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		deps func(*fixture) engine_run.Deps
		code connect.Code
	}{
		{"no org holds Engine", func(f *fixture) engine_run.Deps { return f.deps() }, connect.CodePermissionDenied},
		{"the deployment's gate with no control plane", func(f *fixture) engine_run.Deps {
			d := f.deps()
			d.Gate = featuregate.NewEntitled(nil, nil)
			return d
		}, connect.CodePermissionDenied},
		{"a deployment with no orgs", func(f *fixture) engine_run.Deps {
			d := f.deps()
			d.Orgs = nil
			return d
		}, connect.CodePermissionDenied},
		{"the grant cannot be read", func(f *fixture) engine_run.Deps {
			f.gate.AllowedFunc = func(context.Context, featuregate.Feature, string, string) (bool, error) {
				return false, errors.New("control plane unreachable")
			}
			return f.deps()
		}, connect.CodeUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, orgA) // Engine granted to no org
			f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted)
			_, c := engine_run.NewTestEngineRunServer(t, engine_run.WithEngineRunDeps(tc.deps(f)))
			for _, m := range methods(t) {
				invoke, ok := calls[m]
				require.Truef(t, ok, "EngineRunService.%s has no entry in calls: add one", m)
				err := invoke(context.Background(), c)
				require.Errorf(t, err, "%s", m)
				require.Equalf(t, tc.code, connect.CodeOf(err), "%s: %v", m, err)
				if tc.code == connect.CodePermissionDenied {
					require.Equalf(t, errreason.EngineNotEnabled, reasonOf(err), "%s", m)
				}
			}
			require.Empty(t, f.runs.StartCalls())
			require.Empty(t, f.runs.GetRunCalls())
			require.Empty(t, f.runs.CancelRunCalls())
			require.Empty(t, f.records.RecordEngineRunCalls())
			require.Empty(t, f.records.ListEngineRunsCalls())
			require.Empty(t, f.events.EventsCalls())
			require.Empty(t, f.admission.AdmitCalls(), "admission is asked only once the Engine switch is on")
		})
	}
}

// Every rpc of EngineRunService reaches reliant.v1's internals through the
// shared seam (design §3.1): a new rpc fails here until it names its seam.
func TestEveryRPCGoesThroughTheSeam(t *testing.T) {
	t.Parallel()
	seams := map[string]func(*testing.T, *fixture){
		"StartRun": func(t *testing.T, f *fixture) {
			require.Len(t, f.runs.StartCalls(), 1, "StartRun starts through RunService.Start")
		},
		"GetRun": func(t *testing.T, f *fixture) {
			require.NotEmpty(t, f.runs.GetRunCalls(), "GetRun reads through RunService.GetRun")
		},
		"ListRuns": func(t *testing.T, f *fixture) {
			got := f.records.ListEngineRunsCalls()
			require.Len(t, got, 1)
			require.Equal(t, appUser, got[0].F.UserID, "ListRuns lists only the caller's runs")
			require.Equal(t, orgA, got[0].F.OrgID, "... in the org it acts in")
		},
		"CancelRun": func(t *testing.T, f *fixture) {
			require.Len(t, f.runs.CancelRunCalls(), 1, "CancelRun cancels through RunService.CancelRun")
			require.NotEmpty(t, f.runs.GetRunCalls(), "... after the read GetRun makes")
		},
		"StreamRunEvents": func(t *testing.T, f *fixture) {
			require.NotEmpty(t, f.events.EventsCalls(), "StreamRunEvents reads internal/runlog")
			require.NotEmpty(t, f.runs.GetRunCalls(), "... after the read GetRun makes")
		},
	}
	for _, m := range methods(t) {
		t.Run(m, func(t *testing.T) {
			t.Parallel()
			check, ok := seams[m]
			require.Truef(t, ok, "EngineRunService.%s names no shared seam: add it to seams", m)
			f := newFixture(t, orgA, orgA)
			f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted, core.RunLogRunCompleted)
			require.NoError(t, calls[m](engine_run.AuthedContext(t), f.client(t)))
			check(t, f)
		})
	}
}

// A failed run queued for its machine starts again when the machine connects,
// so a cancel still has something to cancel. Any other ended run is answered
// as it is.
func TestCancelRun_FailedRunOnlyWhileItIsQueuedForItsMachine(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA, orgA)
	for _, id := range []string{"ended", "queued"} {
		f.seedRun(id, orgA, reliantv1.WorkflowState_WORKFLOW_STATE_STOPPED, core.RunLogRunStarted, core.RunLogRunFailed)
		f.v1[id].StopReason = reliantv1.WorkflowStopReason_WORKFLOW_STOP_REASON_FAILED
	}
	f.v1["queued"].Activity = reliantv1.ChatActivity_CHAT_ACTIVITY_QUEUED_FOR_MACHINE
	c := f.client(t)
	ctx := engine_run.AuthedContext(t)

	resp, err := c.CancelRun(ctx, connect.NewRequest(&pb.CancelRunRequest{RunId: "ended"}))
	require.NoError(t, err)
	require.Equal(t, pb.RunStatus_RUN_STATUS_FAILED, resp.Msg.GetRun().GetStatus())
	require.Empty(t, f.runs.CancelRunCalls())

	resp, err = c.CancelRun(ctx, connect.NewRequest(&pb.CancelRunRequest{RunId: "queued"}))
	require.NoError(t, err)
	require.Equal(t, pb.RunStatus_RUN_STATUS_CANCELED, resp.Msg.GetRun().GetStatus())
	require.Len(t, f.runs.CancelRunCalls(), 1)
}

// An app key acting in org A never reaches a run Engine recorded in org B,
// even one its seam would answer, and lists only org A's.
func TestOrgIsolation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA, orgA, orgB)
	f.seedRun("run-a", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted)
	f.seedRun("run-b", orgB, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE, core.RunLogRunStarted)
	c := f.client(t)
	ctx := engine_run.AuthedContext(t)

	_, err := c.GetRun(ctx, connect.NewRequest(&pb.GetRunRequest{RunId: "run-b"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	_, err = c.CancelRun(ctx, connect.NewRequest(&pb.CancelRunRequest{RunId: "run-b"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	require.Empty(t, f.runs.CancelRunCalls(), "a run of another org is never canceled")
	s, err := c.StreamRunEvents(ctx, connect.NewRequest(&pb.StreamRunEventsRequest{RunId: "run-b"}))
	require.NoError(t, err)
	require.False(t, s.Receive())
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(s.Err()))
	require.Empty(t, f.events.EventsCalls(), "no event of another org's run is read")

	list, err := c.ListRuns(ctx, connect.NewRequest(&pb.ListRunsRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetRuns(), 1)
	require.Equal(t, "run-a", list.Msg.GetRuns()[0].GetId())

	got, err := c.GetRun(ctx, connect.NewRequest(&pb.GetRunRequest{RunId: "run-a"}))
	require.NoError(t, err)
	require.Equal(t, pb.RunStatus_RUN_STATUS_RUNNING, got.Msg.GetRun().GetStatus())

	// A run the seam does not answer (another app's, or none) is NotFound.
	_, err = c.GetRun(ctx, connect.NewRequest(&pb.GetRunRequest{RunId: "run-of-another-app"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
}

func TestStartRunRecordsEndUserAndMetadata(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA, orgA)
	c := f.client(t)
	resp, err := c.StartRun(engine_run.AuthedContext(t), connect.NewRequest(&pb.StartRunRequest{
		Workflow: "triage", EndUser: "cust-42", Metadata: map[string]string{"ticket": "T-1"},
		Compute: &pb.Compute{Target: &pb.Compute_NoMachine{NoMachine: true}},
	}))
	require.NoError(t, err)
	run := resp.Msg.GetRun()
	require.Equal(t, "run-1", run.GetId())
	require.Equal(t, "cust-42", run.GetEndUser())
	require.Equal(t, map[string]string{"ticket": "T-1"}, run.GetMetadata())

	starts := f.runs.StartCalls()
	require.Len(t, starts, 1)
	f.mu.Lock()
	prepared := f.startedWith[run.GetId()]
	f.mu.Unlock()
	require.True(t, prepared.opts.NoMachine)
	require.Equal(t, "triage", prepared.msg.GetWorkflow())
	recs := f.records.RecordEngineRunCalls()
	require.Len(t, recs, 1)
	require.Equal(t, "run-1", recs[0].R.RunID)
	require.Equal(t, appUser, recs[0].R.UserID)
	require.Equal(t, map[string]string{"ticket": "T-1"}, recs[0].R.Metadata)
	require.Equal(t, "cust-42", recs[0].R.EndUser)
	require.Equal(t, orgA, recs[0].R.OrgID)

	// Bounds the proto declares are enforced: no interceptor does.
	for name, bad := range map[string]*pb.StartRunRequest{
		"no workflow":       {},
		"a bad meta key":    {Workflow: "w", Metadata: map[string]string{"has space": "v"}},
		"too many tags":     {Workflow: "w", Metadata: tooMany(33)},
		"an empty key":      {Workflow: "w", IdempotencyKey: proto.String("")},
		"a long end user":   {Workflow: "w", EndUser: string(make([]byte, 256))},
		"an empty daemon":   {Workflow: "w", Compute: &pb.Compute{Target: &pb.Compute_DaemonId{}}},
		"a long meta value": {Workflow: "w", Metadata: map[string]string{"k": string(make([]byte, 513))}},
	} {
		_, err := c.StartRun(engine_run.AuthedContext(t), connect.NewRequest(bad))
		require.Equalf(t, connect.CodeInvalidArgument, connect.CodeOf(err), "%s: %v", name, err)
	}
	require.Len(t, f.runs.StartCalls(), 1, "an invalid request starts nothing")
}

// A new run is admitted before it starts, in the org it is charged to: a
// refusal reaches the caller with its typed reason, and starts and records
// nothing.
func TestStartRunAdmitsTheRunsOrg(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		admit  error
		code   connect.Code
		reason string
	}{
		{"no Engine rate", &engineadmission.Refusal{Reason: engineadmission.ReasonRateNotConfigured},
			connect.CodeFailedPrecondition, string(engineadmission.ReasonRateNotConfigured)},
		{"a wallet that cannot cover a node", &engineadmission.Refusal{Reason: engineadmission.ReasonWalletInsufficient, BalanceUSDNanos: 1, NodeExecutionRateUSDNanos: 2000},
			connect.CodeFailedPrecondition, string(engineadmission.ReasonWalletInsufficient)},
		{"control plane unreachable", &engineadmission.Refusal{Reason: engineadmission.ReasonUnavailable},
			connect.CodeUnavailable, string(engineadmission.ReasonUnavailable)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, orgA, orgA)
			f.admission.AdmitFunc = func(context.Context, string) error { return tc.admit }
			_, err := f.client(t).StartRun(engine_run.AuthedContext(t), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf"}))
			require.Equal(t, tc.code, connect.CodeOf(err), "%v", err)
			require.Equal(t, tc.reason, reasonOf(err))
			require.Len(t, f.admission.AdmitCalls(), 1)
			require.Equal(t, orgA, f.admission.AdmitCalls()[0].OrgID, "the run's org is admitted")
			require.Empty(t, f.v1, "a refused run is never started")
			require.Empty(t, f.records.RecordEngineRunCalls(), "... nor recorded")
		})
	}

	t.Run("admitted", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, orgA, orgA)
		resp, err := f.client(t).StartRun(engine_run.AuthedContext(t), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf"}))
		require.NoError(t, err)
		require.Equal(t, "run-1", resp.Msg.GetRun().GetId())
		require.Len(t, f.admission.AdmitCalls(), 1)
		require.Equal(t, orgA, f.admission.AdmitCalls()[0].OrgID)
	})
}

func tooMany(n int) map[string]string {
	m := map[string]string{}
	for i := range n {
		m[fmt.Sprintf("k%d", i)] = "v"
	}
	return m
}

// A stream resumes after the seq the reader names, sends each event once, in
// order, and ends after the run's terminal event.
func TestStreamRunEventsResumesFromAfterSeq(t *testing.T) {
	t.Parallel()
	f := newFixture(t, orgA, orgA)
	f.seedRun("seeded", orgA, reliantv1.WorkflowState_WORKFLOW_STATE_ACTIVE,
		core.RunLogRunStarted, core.RunLogNodeStarted, core.RunLogNodeCompleted, core.RunLogMessageCompleted, core.RunLogRunCompleted)
	c := f.client(t)
	s, err := c.StreamRunEvents(engine_run.AuthedContext(t), connect.NewRequest(&pb.StreamRunEventsRequest{RunId: "seeded", AfterSeq: 2}))
	require.NoError(t, err)
	var seqs []int64
	var types []string
	for s.Receive() {
		e := s.Msg().GetEvent()
		require.NotNil(t, e)
		seqs = append(seqs, e.GetSeq())
		types = append(types, e.GetType())
		require.Equal(t, float64(e.GetSeq()), e.GetPayload().GetFields()["n"].GetNumberValue())
	}
	require.NoError(t, s.Err())
	require.Equal(t, []int64{3, 4, 5}, seqs)
	require.Equal(t, []string{"node.completed", "message.completed", "run.completed"}, types)
	ev := f.events.EventsCalls()
	require.Equal(t, int64(2), ev[0].AfterSeq)
	require.Equal(t, appUser, ev[0].UserID, "runlog checks the caller owns the run")
}
