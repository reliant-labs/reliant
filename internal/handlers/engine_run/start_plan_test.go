package engine_run_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/errreason"
	engine_run "github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// StartRun runs what the app published: a ref resolves in the app's org to
// the version the run is pinned to, and the run starts that bundle's root
// (workflowcatalog.Resolver; design §3.6, D6).
func TestStartRunLaunchesThePublishedVersion(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	f.catalog.ResolveFunc = func(_ context.Context, _, org, ref string) (*workflowcatalog.Resolved, error) {
		require.Equal(t, "triage@prod", ref)
		return &workflowcatalog.Resolved{Name: "triage", Version: 3, Label: "prod", RootRef: "triage", CatalogPin: "published:ver-3"}, nil
	}
	b := newBoundServer(t, f)

	resp, err := b.client(b.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "triage@prod"}))
	require.NoError(t, err)
	got := f.startedWith[resp.Msg.GetRun().GetId()]
	require.Equal(t, "triage", got.msg.GetWorkflow(), "the bundle's root starts")
	require.Equal(t, "published:ver-3", got.opts.CatalogPin, "pinned to the resolved version")
	require.True(t, got.opts.NoMachine, "an unset compute runs a machine-free version with no machine")

	calls := f.catalog.ResolveCalls()
	require.Len(t, calls, 1)
	require.Equal(t, appUser, calls[0].UserID)
	require.Empty(t, calls[0].OrgID, "the catalog resolves in the org the caller acts in, never a request's")

	// The record keeps what the app asked for.
	rec, ok := f.recs[resp.Msg.GetRun().GetId()]
	require.True(t, ok)
	require.Equal(t, "triage@prod", rec.Workflow)
}

// A ref the catalog does not know starts nothing.
func TestStartRunRefusesAnUnpublishedWorkflow(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	f.catalog.ResolveFunc = func(context.Context, string, string, string) (*workflowcatalog.Resolved, error) {
		return nil, svcerr.NotFound("published workflow")
	}
	b := newBoundServer(t, f)

	_, err := b.client(b.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "nope"}))
	require.Equal(t, connect.CodeNotFound, connect.CodeOf(err), "%v", err)
	require.Empty(t, f.runs.StartCalls())
}

// no_machine is allowed only for a version that needs no machine; one that
// does is refused before anything starts, and an unset compute leaves it to
// the workflow (it needs a machine, so it is not forced to none).
func TestStartRunNoMachineOnlyWhereTheVersionNeedsNone(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	f.catalog.ResolveFunc = func(_ context.Context, _, _, ref string) (*workflowcatalog.Resolved, error) {
		return &workflowcatalog.Resolved{Name: ref, Version: 1, RootRef: ref, CatalogPin: "published:" + ref, MachineRequirements: []string{"shell"}}, nil
	}
	b := newBoundServer(t, f)
	c := b.client(b.appKey)

	_, err := c.StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{
		Workflow: "builder", Compute: &pb.Compute{Target: &pb.Compute_NoMachine{NoMachine: true}},
	}))
	require.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err), "%v", err)
	require.Equal(t, errreason.NoMachine, reasonOf(err))
	require.Empty(t, f.runs.StartCalls())

	resp, err := c.StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "builder"}))
	require.NoError(t, err)
	require.False(t, f.startedWith[resp.Msg.GetRun().GetId()].opts.NoMachine)

	resp, err = c.StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{
		Workflow: "builder", Compute: &pb.Compute{Target: &pb.Compute_DaemonId{DaemonId: "d-1"}},
	}))
	require.NoError(t, err)
	got := f.startedWith[resp.Msg.GetRun().GetId()]
	require.False(t, got.opts.NoMachine)
	require.Equal(t, "d-1", got.opts.DaemonID)
}

// A builtin runs as it is: the catalog is not asked and nothing is pinned.
func TestStartRunBuiltinBypassesTheCatalog(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	b := newBoundServer(t, f)

	resp, err := b.client(b.appKey).StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "builtin://agent"}))
	require.NoError(t, err)
	got := f.startedWith[resp.Msg.GetRun().GetId()]
	require.Equal(t, "builtin://agent", got.msg.GetWorkflow())
	require.Empty(t, got.opts.CatalogPin)
	require.False(t, got.opts.NoMachine, "a builtin keeps reliant.v1's rule for an unset compute")
	require.Empty(t, f.catalog.ResolveCalls())
}

// An app key's run is hosted in the app's own hidden project unless it names
// one, and is attributed to the app for metering.
func TestStartRunHostsAnAppRunInItsAppProject(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	b := newBoundServer(t, f)
	c := b.client(b.appKey)

	resp, err := c.StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf"}))
	require.NoError(t, err)
	got := f.startedWith[resp.Msg.GetRun().GetId()]
	require.Equal(t, "app-project-"+appUser, got.opts.ProjectID)
	require.Equal(t, appUser, got.opts.EngineAppID)
	calls := f.appProjects.EnsureEngineAppProjectCalls()
	require.Len(t, calls, 1)
	require.Equal(t, appUser, calls[0].UserID)
	require.Equal(t, orgA, calls[0].OrgID)

	// A named project (a BYOC run working in a repository) is used as is;
	// StartChat decides whether the app may write it.
	resp, err = c.StartRun(context.Background(), connect.NewRequest(&pb.StartRunRequest{
		Workflow: "wf", ProjectId: proto.String("proj-repo"),
		Compute: &pb.Compute{Target: &pb.Compute_DaemonId{DaemonId: "d-1"}},
	}))
	require.NoError(t, err)
	require.Equal(t, "proj-repo", f.startedWith[resp.Msg.GetRun().GetId()].opts.ProjectID)
	require.Len(t, f.appProjects.EnsureEngineAppProjectCalls(), 1, "a named project creates no app project")
}

// A person with Engine on starts runs as themselves: reliant.v1's default
// project, no app project, no app attribution.
func TestStartRunByAPersonKeepsTheirDefaultProject(t *testing.T) {
	f := newFixture(t, orgA, orgA)
	c := f.client(t)

	resp, err := c.StartRun(engine_run.AuthedContext(t), connect.NewRequest(&pb.StartRunRequest{Workflow: "wf"}))
	require.NoError(t, err)
	got := f.startedWith[resp.Msg.GetRun().GetId()]
	require.Empty(t, got.opts.ProjectID)
	require.Empty(t, got.opts.EngineAppID)
	require.Empty(t, f.appProjects.EnsureEngineAppProjectCalls())
}
