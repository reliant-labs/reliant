package engine_run_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/engineadmission"
	"github.com/reliant-labs/reliant/internal/errreason"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/handlers/run"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// idemNow is the fixtures' timestamp: data, not a clock.
var idemNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// A StartRun through Engine is idempotent by reliant.v1's own keys
// (internal/runstart, over a real database): the same request replays the
// run, and a request that differs only in what is Engine's own (end_user,
// metadata) is refused, not silently answered with the first run.
func TestStartRunIsIdempotentThroughEngine(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)

	// The chat service the seam delegates to writes the chat and its root
	// run, as StartChat does; everything else is the real store.
	var started atomic.Int32
	chats := &run.MockChat{StartWorkflowFunc: func(ctx context.Context, req *connect.Request[reliantv1.StartChatRequest]) (*connect.Response[reliantv1.StartChatResponse], error) {
		n := started.Add(1)
		chat, wf := fmt.Sprintf("chat-idem-%d", n), fmt.Sprintf("run-idem-%d", n)
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
			VALUES ($1,$1,$2,$3,$4,$4,$4)`, chat, req.Msg.GetProjectId(), storetest.SeedUserID, idemNow); err != nil {
			return nil, err
		}
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, chat_id, workflow_name, thread, created_at)
			VALUES ($1,$2,$3,$1,$4)`, wf, chat, req.Msg.GetWorkflow(), idemNow); err != nil {
			return nil, err
		}
		return connect.NewResponse(&reliantv1.StartChatResponse{WorkflowId: wf}), nil
	}}
	runs, err := run.New(run.Deps{
		Logger: testkit.Logger(t), Config: &config.Config{},
		Repo:      rowreads.WithRepo(env.Repo),
		RunLists:  store.NewRunListExtStore(env.ORM),
		Workflows: store.NewWorkflowExtStore(env.ORM),
		ChatRows:  store.NewChatExtStore(env.ORM),
		ChatViews: store.NewChatsWithActivityExtStore(env.ORM),
		Chats:     chats,
		StartKeys: runstart.New(runstart.Deps{Store: store.NewRunStartKeyExtStore(env.ORM)}),
	})
	require.NoError(t, err)

	f := newFixture(t, orgA, orgA)
	deps := f.deps()
	deps.Runs = runs
	deps.Records = store.NewEngineRunExtStore(env.ORM)
	_, c := engine_run.NewTestEngineRunServer(t, engine_run.WithEngineRunDeps(deps))
	ctx := engine_run.AuthedContext(t)

	req := func() *pb.StartRunRequest {
		return &pb.StartRunRequest{
			Workflow: "triage", EndUser: "cust-1",
			Compute:  &pb.Compute{Target: &pb.Compute_NoMachine{NoMachine: true}},
			Metadata: map[string]string{"ticket": "T-9"}, IdempotencyKey: proto.String("start-T-9"),
		}
	}
	first, err := c.StartRun(ctx, connect.NewRequest(req()))
	require.NoError(t, err)
	require.Equal(t, "run-idem-1", first.Msg.GetRun().GetId())

	again, err := c.StartRun(ctx, connect.NewRequest(req()))
	require.NoError(t, err)
	require.Equal(t, first.Msg.GetRun().GetId(), again.Msg.GetRun().GetId(), "a retry replays the run")
	require.Equal(t, int32(1), started.Load(), "nothing starts twice")

	for name, mutate := range map[string]func(*pb.StartRunRequest){
		"another end user": func(r *pb.StartRunRequest) { r.EndUser = "cust-2" },
		"other metadata":   func(r *pb.StartRunRequest) { r.Metadata["ticket"] = "T-10" },
		"another workflow": func(r *pb.StartRunRequest) { r.Workflow = "builtin://other" },
		"different compute": func(r *pb.StartRunRequest) {
			r.Compute = &pb.Compute{Target: &pb.Compute_DaemonId{DaemonId: "other-daemon"}}
		},
	} {
		r := req()
		mutate(r)
		_, err := c.StartRun(ctx, connect.NewRequest(r))
		require.Equalf(t, connect.CodeAlreadyExists, connect.CodeOf(err), "%s: %v", name, err)
		require.Equalf(t, errreason.IdempotencyKeyReused, reasonOf(err), "%s", name)
	}
	require.Equal(t, int32(1), started.Load())

	// The run is Engine's, listed with what it was started with.
	list, err := c.ListRuns(ctx, connect.NewRequest(&pb.ListRunsRequest{EndUser: proto.String("cust-1")}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetRuns(), 1)
	require.Equal(t, map[string]string{"ticket": "T-9"}, list.Msg.GetRuns()[0].GetMetadata())

	// A new key starts a new run.
	r := req()
	r.IdempotencyKey = proto.String("start-T-9-b")
	next, err := c.StartRun(ctx, connect.NewRequest(r))
	require.NoError(t, err)
	require.Equal(t, "run-idem-2", next.Msg.GetRun().GetId())
	require.Len(t, f.admission.AdmitCalls(), 2, "each new run is admitted")

	// The org's wallet runs dry: a replay still answers with the run it
	// started (it was admitted then), and admission is not asked again.
	f.admission.AdmitFunc = func(context.Context, string) error {
		return &engineadmission.Refusal{Reason: engineadmission.ReasonWalletInsufficient}
	}
	replay, err := c.StartRun(ctx, connect.NewRequest(req()))
	require.NoError(t, err)
	require.Equal(t, first.Msg.GetRun().GetId(), replay.Msg.GetRun().GetId())
	require.Len(t, f.admission.AdmitCalls(), 2, "a replay is never re-admitted")

	// ... while a new key is refused before it starts, and its key is freed:
	// once the wallet is topped up, the same key starts the run.
	fresh := req()
	fresh.IdempotencyKey = proto.String("start-T-9-dry")
	_, err = c.StartRun(ctx, connect.NewRequest(fresh))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "%v", err)
	require.Equal(t, string(engineadmission.ReasonWalletInsufficient), reasonOf(err))
	require.Equal(t, int32(2), started.Load(), "a refused run starts nothing")
	f.admission.AdmitFunc = func(context.Context, string) error { return nil }
	topped, err := c.StartRun(ctx, connect.NewRequest(fresh))
	require.NoError(t, err, "the refused start's key was released")
	require.Equal(t, "run-idem-3", topped.Msg.GetRun().GetId())

	for _, resolve := range []func(context.Context, string, string, string) (*workflowcatalog.Resolved, error){
		func(context.Context, string, string, string) (*workflowcatalog.Resolved, error) {
			return nil, svcerr.NotFound("workflow deprecated")
		},
		func(context.Context, string, string, string) (*workflowcatalog.Resolved, error) {
			return &workflowcatalog.Resolved{Name: "triage", RootRef: "triage", MachineRequirements: []string{"shell"}}, nil
		},
	} {
		f.catalog.ResolveFunc = resolve
		calls := len(f.catalog.ResolveCalls())
		replayed, err := c.StartRun(ctx, connect.NewRequest(req()))
		require.NoError(t, err, "catalog changes cannot invalidate an accepted start")
		require.Equal(t, first.Msg.GetRun().GetId(), replayed.Msg.GetRun().GetId())
		require.Len(t, f.catalog.ResolveCalls(), calls, "replay never prepares a new start")
		require.Equal(t, int32(3), started.Load())
	}
}
