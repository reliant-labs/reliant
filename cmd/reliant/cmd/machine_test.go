// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/oauth2"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	controlplanev1 "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	daemonv1 "github.com/reliant-labs/reliant/gen/controlplane/services/daemon/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/daemon/v1/controlplanev1connect"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/cliauth"
	"github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
)

// fakeDaemons is control-plane's DaemonService as Settings -> Machines uses it.
type fakeDaemons struct {
	controlplanev1connect.UnimplementedDaemonServiceHandler
	bearer  string
	resized []string
	resumed []string
	renamed []string
}

func (f *fakeDaemons) UpdateDaemon(_ context.Context, req *connect.Request[daemonv1.UpdateDaemonRequest]) (*connect.Response[daemonv1.UpdateDaemonResponse], error) {
	if req.Msg.GetNewName() == "default" {
		return nil, connect.NewError(connect.CodeAlreadyExists, errors.New(`a machine named "default" already exists; choose another name`))
	}
	f.renamed = append(f.renamed, req.Msg.GetDaemonId()+"="+req.Msg.GetNewName())
	return connect.NewResponse(&daemonv1.UpdateDaemonResponse{}), nil
}

func (f *fakeDaemons) ListDaemons(_ context.Context, req *connect.Request[daemonv1.ListDaemonsRequest]) (*connect.Response[daemonv1.ListDaemonsResponse], error) {
	f.bearer = req.Header().Get("Authorization")
	return connect.NewResponse(&daemonv1.ListDaemonsResponse{Daemons: []*controlplanev1.Daemon{
		{Id: "d-cicd", Name: "cicd", DaemonType: controlplanev1.DaemonType_DAEMON_TYPE_MANAGED,
			Status: controlplanev1.DaemonStatus_DAEMON_STATUS_SUSPENDED, Size: controlplanev1.DaemonSize_DAEMON_SIZE_XL},
		{Id: "d-default", Name: "default", DaemonType: controlplanev1.DaemonType_DAEMON_TYPE_MANAGED,
			Status: controlplanev1.DaemonStatus_DAEMON_STATUS_ACTIVE, Size: controlplanev1.DaemonSize_DAEMON_SIZE_L},
	}}), nil
}

func (f *fakeDaemons) ResizeDaemon(_ context.Context, req *connect.Request[daemonv1.ResizeDaemonRequest]) (*connect.Response[daemonv1.ResizeDaemonResponse], error) {
	f.resized = append(f.resized, req.Msg.GetDaemonId()+"="+machineSizeName(req.Msg.GetSize()))
	return connect.NewResponse(&daemonv1.ResizeDaemonResponse{}), nil
}

func (f *fakeDaemons) ResumeDaemon(_ context.Context, req *connect.Request[daemonv1.ResumeDaemonRequest]) (*connect.Response[daemonv1.ResumeDaemonResponse], error) {
	f.resumed = append(f.resumed, req.Msg.GetDaemonId())
	return connect.NewResponse(&daemonv1.ResumeDaemonResponse{}), nil
}

// The CLI finds the control plane the way login does (the API server's RFC
// 8414 metadata) and calls DaemonService there as the login.
func TestMachineCommandsCallTheControlPlaneAsTheLogin(t *testing.T) {
	isolateControlPlaneEnv(t)
	fake := &fakeDaemons{}
	mux := http.NewServeMux()
	path, handler := controlplanev1connect.NewDaemonServiceHandler(fake)
	mux.Handle(path, handler)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	// One origin plays both the API server (metadata) and the control plane.
	mux.Handle(oauth2.AuthorizationServerMetadataPath, cliauth.MetadataHandler(srv.URL))
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(cliconn.EnvToken, "rlat_login")
	t.Setenv(daemonpolicy.AgentShellEnv, "")

	run := func(args ...string) (string, error) {
		return executeRoot(t, append([]string{"machine"}, args...)...)
	}

	out, err := run("list")
	require.NoError(t, err, "the list does not need the machines' load")
	assert.Equal(t, "Bearer rlat_login", fake.bearer)
	assert.Contains(t, out, "cicd")
	assert.Contains(t, out, "suspended")
	assert.Contains(t, out, "xl")

	_, err = run("resize", "cicd", "2xl")
	require.NoError(t, err)
	_, err = run("start", "d-cicd")
	require.NoError(t, err)
	assert.Equal(t, []string{"d-cicd=2xl"}, fake.resized)
	assert.Equal(t, []string{"d-cicd"}, fake.resumed)

	_, err = run("resize", "cicd", "huge")
	assert.ErrorContains(t, err, "unknown size")
	_, err = run("start", "nope")
	assert.ErrorContains(t, err, "no machine")

	// rename sends only the new name, by id, and reports a refusal verbatim.
	out, err = run("rename", "cicd", "build-box")
	require.NoError(t, err)
	assert.Contains(t, out, "Renamed cicd to build-box (d-cicd)")
	_, err = run("rename", "cicd", "default")
	assert.ErrorContains(t, err, "already exists")
	assert.Equal(t, []string{"d-cicd=build-box"}, fake.renamed)

	// An agent's shell is refused the money-spending and state-changing verbs.
	t.Setenv(daemonpolicy.AgentShellEnv, "1")
	for _, args := range [][]string{{"start", "cicd"}, {"stop", "cicd"}, {"resize", "cicd", "2xl"}} {
		_, err = run(args...)
		assert.ErrorIs(t, err, errAgentCannotManageMachines, args)
	}
	assert.Equal(t, []string{"d-cicd"}, fake.resumed, "a refused start reached the control plane")
}

func TestPrintMachinesShowsEachMachinesLoad(t *testing.T) {
	var out strings.Builder
	require.NoError(t, printMachines(&out, []*controlplanev1.Daemon{{Id: "d-cicd", Name: "cicd"}, {Id: "d-off", Name: "off"}},
		map[string]string{"d-cicd": "CPU 98% busy"}))
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 3)
	assert.True(t, strings.HasSuffix(lines[0], "NOW"), lines[0])
	assert.True(t, strings.HasSuffix(lines[1], "CPU 98% busy"), lines[1])
	assert.True(t, strings.HasSuffix(lines[2], "-"), lines[2])
}

// fakeRegistry is the Reliant API's DaemonRegistryService: machine labels
// and pools.
type fakeRegistry struct {
	reliantv1connect.UnimplementedDaemonRegistryServiceHandler
	bearer   string
	labels   map[string]map[string]string
	pools    map[string]*reliantv1.MachinePoolSpec
	setCalls int
	puts     []*reliantv1.MachinePoolSpec
	deleted  []string
}

func (f *fakeRegistry) ListDaemons(_ context.Context, req *connect.Request[reliantv1.ListDaemonsRequest]) (*connect.Response[reliantv1.ListDaemonsResponse], error) {
	f.bearer = req.Header().Get("Authorization")
	return connect.NewResponse(&reliantv1.ListDaemonsResponse{Daemons: []*reliantv1.DaemonInfo{
		{DaemonId: "d-box", Name: "build-box", Hostname: "box.lan", Labels: f.labels["d-box"]},
		{DaemonId: "d-laptop", Hostname: "laptop", Labels: f.labels["d-laptop"]},
	}}), nil
}

func (f *fakeRegistry) SetMachineLabels(_ context.Context, req *connect.Request[reliantv1.SetMachineLabelsRequest]) (*connect.Response[reliantv1.SetMachineLabelsResponse], error) {
	f.setCalls++
	f.labels[req.Msg.GetDaemonId()] = req.Msg.GetLabels()
	return connect.NewResponse(&reliantv1.SetMachineLabelsResponse{Daemon: &reliantv1.DaemonInfo{
		DaemonId: req.Msg.GetDaemonId(), Labels: req.Msg.GetLabels(),
	}}), nil
}

func (f *fakeRegistry) ListMachinePools(context.Context, *connect.Request[reliantv1.ListMachinePoolsRequest]) (*connect.Response[reliantv1.ListMachinePoolsResponse], error) {
	var out []*reliantv1.MachinePool
	for _, name := range []string{"gate", "pipeline"} {
		spec, ok := f.pools[name]
		if !ok {
			continue
		}
		p := &reliantv1.MachinePool{Id: "mp-" + name, Spec: proto.Clone(spec).(*reliantv1.MachinePoolSpec)}
		if name == "pipeline" {
			p.Members = []*reliantv1.MachinePoolMember{{DaemonId: "d-box", Name: "build-box", State: "connected", LiveRuns: 1, Size: "2xl"}}
			p.Warnings = []string{"1 member, min_members is 2"}
		}
		out = append(out, p)
	}
	return connect.NewResponse(&reliantv1.ListMachinePoolsResponse{Pools: out}), nil
}

func (f *fakeRegistry) PutMachinePool(_ context.Context, req *connect.Request[reliantv1.PutMachinePoolRequest]) (*connect.Response[reliantv1.PutMachinePoolResponse], error) {
	spec := req.Msg.GetPool()
	f.puts = append(f.puts, proto.Clone(spec).(*reliantv1.MachinePoolSpec))
	f.pools[spec.GetName()] = spec
	return connect.NewResponse(&reliantv1.PutMachinePoolResponse{Pool: &reliantv1.MachinePool{Id: "mp-" + spec.GetName(), Spec: spec}}), nil
}

func (f *fakeRegistry) DeleteMachinePool(_ context.Context, req *connect.Request[reliantv1.DeleteMachinePoolRequest]) (*connect.Response[reliantv1.DeleteMachinePoolResponse], error) {
	if req.Msg.GetName() == "pipeline" {
		return nil, connect.NewError(connect.CodeFailedPrecondition, errors.New("a trigger still runs on machine pool pipeline"))
	}
	f.deleted = append(f.deleted, req.Msg.GetName())
	return connect.NewResponse(&reliantv1.DeleteMachinePoolResponse{}), nil
}

// personGatedRegistry is fakeRegistry for reads, and the real
// DaemonRegistryService for the three writes, so the refusal the CLI shows is
// the one the server sends.
type personGatedRegistry struct {
	*fakeRegistry
	real *daemon_registry.Service
}

func (r personGatedRegistry) SetMachineLabels(ctx context.Context, req *connect.Request[reliantv1.SetMachineLabelsRequest]) (*connect.Response[reliantv1.SetMachineLabelsResponse], error) {
	return r.real.SetMachineLabels(ctx, req)
}

func (r personGatedRegistry) PutMachinePool(ctx context.Context, req *connect.Request[reliantv1.PutMachinePoolRequest]) (*connect.Response[reliantv1.PutMachinePoolResponse], error) {
	return r.real.PutMachinePool(ctx, req)
}

func (r personGatedRegistry) DeleteMachinePool(ctx context.Context, req *connect.Request[reliantv1.DeleteMachinePoolRequest]) (*connect.Response[reliantv1.DeleteMachinePoolResponse], error) {
	return r.real.DeleteMachinePool(ctx, req)
}

// personGatedServer serves the DaemonRegistryService over fake (reads) and
// the real service (the three writes), as the API edge installs an `rlat_`
// access token with principal p. writes counts the writes that reached the
// store.
func personGatedServer(t *testing.T, fake *fakeRegistry, p *fat.Principal, writes *int) {
	t.Helper()
	registry, err := daemon_registry.New(daemon_registry.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: &config.Config{},
		Mirror: &daemon_registry.MockMirror{},
		Repo: &daemon_registry.MockRepository{
			GetDaemonFunc: func(_ context.Context, id string) (*db.Daemon, error) {
				return &db.Daemon{ID: id, UserID: "u"}, nil
			},
			ListDaemonsByUserIDFunc: func(context.Context, string) ([]*db.Daemon, error) { return nil, nil },
		},
		Pools: &daemon_registry.MockPools{
			SetDaemonLabelsFunc: func(context.Context, string, string, map[string]string) (bool, error) {
				*writes++
				return true, nil
			},
			PutMachinePoolFunc: func(_ context.Context, p *core.MachinePool, _ string, _ time.Time) (*core.MachinePool, error) {
				*writes++
				return p, nil
			},
			DeleteMachinePoolByNameFunc: func(context.Context, string, string) error {
				*writes++
				return nil
			},
			ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) { return nil, nil },
			ListMachinePoolMembersFunc: func(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
				return nil, nil
			},
		},
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewDaemonRegistryServiceHandler(personGatedRegistry{fakeRegistry: fake, real: registry},
		connect.WithInterceptors(svcerr.Interceptor())))
	edge := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), auth.UserIDContextKey, "u")
		ctx = auth.WithMachineToken(auth.WithCredential(ctx, auth.CredentialAccessToken), p)
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
	srv := httptest.NewServer(edge)
	t.Cleanup(srv.Close)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(cliconn.EnvToken, "rlat_login")
	t.Setenv(daemonpolicy.AgentShellEnv, "")
}

var machineWriteArgs = [][]string{
	{"label", "build-box", "pool=pipeline"},
	{"pool", "put", "pipeline", "--max-runs-per-member", "3"},
	{"pool", "rm", "pipeline"},
}

// `reliant machine label` and `reliant machine pool put|rm` shipped (v1.23.0)
// writing with the CLI login, so the server keeps taking those writes from it
// (deprecated, logged): v1 never breaks a released command.
func TestMachineLabelAndPoolWritesWithTheCLILoginStillWork(t *testing.T) {
	isolateControlPlaneEnv(t)
	fake := &fakeRegistry{
		labels: map[string]map[string]string{"d-box": {"team": "ci"}},
		pools:  map[string]*reliantv1.MachinePoolSpec{"pipeline": {Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MemberIdleTimeout: "10m"}},
	}
	var writes int
	personGatedServer(t, fake, &fat.Principal{ActingUserID: "u", Scopes: fat.SetOf(fat.ScopeReliantAPI, cliauth.ScopeMachines)}, &writes)

	for _, args := range machineWriteArgs {
		_, err := executeRoot(t, append([]string{"machine"}, args...)...)
		require.NoError(t, err, args)
	}
	assert.Equal(t, 3, writes, "every CLI-login write reached the store")
}

// A machine's own credential is never a pool writer: label and pool put|rm
// are refused with PermissionDenied (reason person_required), the message
// says how the change can be made instead, and nothing is written.
func TestMachineLabelAndPoolWritesWithADaemonCredentialNeedAPerson(t *testing.T) {
	isolateControlPlaneEnv(t)
	fake := &fakeRegistry{
		labels: map[string]map[string]string{"d-box": {"team": "ci"}},
		pools:  map[string]*reliantv1.MachinePoolSpec{"pipeline": {Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MemberIdleTimeout: "10m"}},
	}
	var writes int
	personGatedServer(t, fake, &fat.Principal{
		ActingUserID: "u", AllScopes: true, Scopes: fat.SetOf(fat.ScopeDaemonConnect),
		Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: "d-box"},
	}, &writes)

	for _, args := range machineWriteArgs {
		_, err := executeRoot(t, append([]string{"machine"}, args...)...)
		require.Error(t, err, args)
		assert.Equal(t, connect.CodePermissionDenied, connect.CodeOf(err), args)
		var ce *connect.Error
		require.True(t, errors.As(err, &ce), args)
		assert.Equal(t, auth.ReasonPersonRequired, ce.Meta().Get(svcerr.ReasonHeader), args)
		assert.ErrorContains(t, err, "Only a person can", args)
		assert.ErrorContains(t, err, "approve its card", args)
		assert.ErrorContains(t, err, "reliant daemon start --label", args)
	}
	assert.Zero(t, writes, "a refused write reached the store")
	assert.Equal(t, map[string]string{"team": "ci"}, fake.labels["d-box"])
}

// label and pool talk to the Reliant API (not the control plane) as the
// login: label merges by default, put overlays only the flags passed onto
// the stored pool, and an agent's shell is refused the writes but may list.
func TestMachineLabelAndPoolCommands(t *testing.T) {
	isolateControlPlaneEnv(t)
	fake := &fakeRegistry{
		labels: map[string]map[string]string{"d-box": {"team": "ci", "gate": "yes"}},
		pools: map[string]*reliantv1.MachinePoolSpec{"pipeline": {
			Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 2,
			MinMembers: 2, MaxMembers: 4, MemberSize: "2xl", MemberIdleTimeout: "10m",
		}},
	}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewDaemonRegistryServiceHandler(fake))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(cliconn.EnvToken, "rlat_login")
	t.Setenv(daemonpolicy.AgentShellEnv, "")

	run := func(args ...string) (string, error) {
		return executeRoot(t, append([]string{"machine"}, args...)...)
	}

	// Merge by name, the login's bearer.
	out, err := run("label", "build-box", "pool=pipeline")
	require.NoError(t, err)
	assert.Equal(t, "Bearer rlat_login", fake.bearer)
	assert.Equal(t, map[string]string{"team": "ci", "gate": "yes", "pool": "pipeline"}, fake.labels["d-box"])
	assert.Contains(t, out, "build-box (d-box) labels: gate=yes,pool=pipeline,team=ci")

	// --remove, by id; a machine with no name is found by hostname.
	_, err = run("label", "d-box", "--remove", "gate")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "ci", "pool": "pipeline"}, fake.labels["d-box"])
	_, err = run("label", "laptop", "pool=gate,gate=yes")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pool": "gate", "gate": "yes"}, fake.labels["d-laptop"])

	// --replace makes the named labels the only ones.
	_, err = run("label", "build-box", "--replace", "pool=gate")
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"pool": "gate"}, fake.labels["d-box"])

	// Refused before any call: a bad label, nothing to do, an unknown machine.
	calls := fake.setCalls
	_, err = run("label", "build-box", "Pool=x")
	assert.ErrorContains(t, err, "lowercase slugs")
	_, err = run("label", "build-box", "pool")
	assert.ErrorContains(t, err, "not key=value")
	_, err = run("label", "build-box")
	assert.ErrorContains(t, err, "name labels to set")
	_, err = run("label", "nope", "pool=x")
	assert.ErrorContains(t, err, "no machine")
	assert.Equal(t, calls, fake.setCalls)

	// put on an existing pool changes only what was passed.
	out, err = run("pool", "put", "pipeline", "--max-runs-per-member", "3")
	require.NoError(t, err)
	require.Len(t, fake.puts, 1)
	assert.True(t, proto.Equal(&reliantv1.MachinePoolSpec{
		Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 3,
		MinMembers: 2, MaxMembers: 4, MemberSize: "2xl", MemberIdleTimeout: "10m",
	}, fake.puts[0]), "got %v", fake.puts[0])
	assert.Contains(t, out, "pipeline")

	// put on a new pool sends what was passed and nothing else.
	_, err = run("pool", "put", "gate", "--selector", "pool=pipeline", "--selector", "gate=yes", "--member-idle-timeout", "15m")
	require.NoError(t, err)
	require.Len(t, fake.puts, 2)
	assert.True(t, proto.Equal(&reliantv1.MachinePoolSpec{
		Name: "gate", Selector: map[string]string{"pool": "pipeline", "gate": "yes"}, MemberIdleTimeout: "15m",
	}, fake.puts[1]), "got %v", fake.puts[1])
	_, err = run("pool", "put", "gate", "--selector", "gate")
	assert.ErrorContains(t, err, "not key=value")
	_, err = run("pool", "put", "Gate")
	assert.ErrorContains(t, err, "lowercase slug")
	assert.Len(t, fake.puts, 2)

	// ls: each pool, its selector and per-member limit, members and warnings.
	out, err = run("pool", "ls")
	require.NoError(t, err)
	assert.Contains(t, out, "gate=yes,pool=pipeline")
	assert.Regexp(t, `pipeline\s+pool=pipeline\s+3\s+1\s+2\s+4\s+2xl\s+10m`, out)
	assert.Regexp(t, `build-box\s+d-box\s+connected\s+1\s+2xl`, out)
	assert.Contains(t, out, "warning: 1 member, min_members is 2")
	assert.Contains(t, out, "no members: label a machine gate=yes,pool=pipeline")

	// rm reports a refusal verbatim.
	out, err = run("pool", "rm", "gate")
	require.NoError(t, err)
	assert.Contains(t, out, "Deleted machine pool gate.")
	_, err = run("pool", "rm", "pipeline")
	assert.ErrorContains(t, err, "a trigger still runs")
	assert.Equal(t, []string{"gate"}, fake.deleted)

	// An agent's shell may list, never write.
	t.Setenv(daemonpolicy.AgentShellEnv, "1")
	for _, args := range [][]string{{"label", "build-box", "pool=x"}, {"pool", "put", "pipeline"}, {"pool", "rm", "gate"}} {
		_, err = run(args...)
		assert.ErrorIs(t, err, errAgentCannotChangeLabels, args)
	}
	_, err = run("pool", "ls")
	require.NoError(t, err)
	assert.Len(t, fake.puts, 2)
	assert.Equal(t, []string{"gate"}, fake.deleted)
}

// put --reserved / --reserved-min-priority set the reservation and leave the
// rest of the pool as stored; a put without them sends the stored reservation
// back unchanged; ls says what is reserved, and for whom.
func TestMachinePoolReservedSlots(t *testing.T) {
	isolateControlPlaneEnv(t)
	fake := &fakeRegistry{
		labels: map[string]map[string]string{"d-box": {"pool": "pipeline"}},
		pools: map[string]*reliantv1.MachinePoolSpec{"pipeline": {
			Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 10, MemberIdleTimeout: "10m",
			ReservedSlots: proto.Uint32(0), ReservedMinPriority: proto.Int32(0),
		}},
	}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewDaemonRegistryServiceHandler(fake))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(cliconn.EnvToken, "rlat_login")
	t.Setenv(daemonpolicy.AgentShellEnv, "")
	run := func(args ...string) (string, error) {
		return executeRoot(t, append([]string{"machine"}, args...)...)
	}

	out, err := run("pool", "put", "pipeline", "--reserved", "2", "--reserved-min-priority", "10")
	require.NoError(t, err)
	require.Len(t, fake.puts, 1)
	assert.True(t, proto.Equal(&reliantv1.MachinePoolSpec{
		Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 10, MemberIdleTimeout: "10m",
		ReservedSlots: proto.Uint32(2), ReservedMinPriority: proto.Int32(10),
	}, fake.puts[0]), "got %v", fake.puts[0])
	assert.Contains(t, out, "reserved 2 for priority ≥ 10: a run below it uses at most 8 slot(s) of a member")

	// A put of another field sends the stored reservation back as it is.
	_, err = run("pool", "put", "pipeline", "--max-runs-per-member", "12")
	require.NoError(t, err)
	require.Len(t, fake.puts, 2)
	assert.Equal(t, uint32(12), fake.puts[1].GetMaxRunsPerMember())
	assert.Equal(t, uint32(2), fake.puts[1].GetReservedSlots())
	assert.Equal(t, int32(10), fake.puts[1].GetReservedMinPriority())

	out, err = run("pool", "ls")
	require.NoError(t, err)
	assert.Contains(t, out, "reserved 2 for priority ≥ 10: a run below it uses at most 10 slot(s) of a member")

	// --reserved 0 clears it, and ls then says nothing about it.
	_, err = run("pool", "put", "pipeline", "--reserved", "0")
	require.NoError(t, err)
	require.Len(t, fake.puts, 3)
	require.NotNil(t, fake.puts[2].ReservedSlots)
	assert.Equal(t, uint32(0), fake.puts[2].GetReservedSlots())
	out, err = run("pool", "ls")
	require.NoError(t, err)
	assert.NotContains(t, out, "reserved")
}

// ls lists a pool's waiting runs in placement order, saying what each is.
func TestPrintPoolWaiters(t *testing.T) {
	var b strings.Builder
	require.NoError(t, printPoolWaiters(&b, []*reliantv1.MachinePoolWaiter{
		{Position: 1, Priority: 10, EffectivePriority: 10, Workflow: "main-red-fix", TriggerEventId: "ev-1"},
		{Position: 2, Priority: 0, EffectivePriority: 2, Workflow: "pr", WorkflowId: "wf-1", Scope: "review"},
	}))
	out := b.String()
	assert.Contains(t, out, "2 run(s) waiting for a slot:")
	assert.Regexp(t, `1\s+10\s+main-red-fix\s+-\s+firing ev-1`, out)
	assert.Regexp(t, `2\s+0 \(aged to 2\)\s+pr\s+-\s+run wf-1 node review`, out)

	b.Reset()
	require.NoError(t, printPoolWaiters(&b, nil))
	assert.Empty(t, b.String())
}

// memberLimitsResponseRegistry simulates an older server dropping the new
// field, or a server acknowledging a different result than requested.
type memberLimitsResponseRegistry struct {
	*fakeRegistry
	limits *reliantv1.MachinePoolMemberLimits
}

func (f memberLimitsResponseRegistry) PutMachinePool(ctx context.Context, req *connect.Request[reliantv1.PutMachinePoolRequest]) (*connect.Response[reliantv1.PutMachinePoolResponse], error) {
	resp, err := f.fakeRegistry.PutMachinePool(ctx, req)
	if err == nil {
		resp.Msg.Pool.Spec.MemberLimits = f.limits
	}
	return resp, err
}

func TestMachinePoolMemberLimitsResponse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		flag   string
		limits *reliantv1.MachinePoolMemberLimits
		want   string
	}{
		{name: "older server", flag: "d-box=2:0", want: "server does not support --member-limit"},
		{name: "older server removal", flag: "d-box=none", want: "server does not support --member-limit"},
		{name: "missing entry", flag: "d-box=2:0", limits: &reliantv1.MachinePoolMemberLimits{}, want: "server did not apply"},
		{name: "wrong limit", flag: "d-box=2:0", limits: &reliantv1.MachinePoolMemberLimits{ByMachine: map[string]*reliantv1.MachinePoolMemberLimit{"d-box": {MaxRuns: 3, ReservedSlots: proto.Uint32(0)}}}, want: "server did not apply"},
		{name: "missing explicit reservation", flag: "d-box=2:0", limits: &reliantv1.MachinePoolMemberLimits{ByMachine: map[string]*reliantv1.MachinePoolMemberLimit{"d-box": {MaxRuns: 2}}}, want: "server did not apply"},
		{name: "ignored removal", flag: "d-box=none", limits: &reliantv1.MachinePoolMemberLimits{ByMachine: map[string]*reliantv1.MachinePoolMemberLimit{"d-box": {MaxRuns: 3}}}, want: "server did not apply"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolateControlPlaneEnv(t)
			fake := &fakeRegistry{pools: map[string]*reliantv1.MachinePoolSpec{"pipeline": {
				Name: "pipeline", MaxRunsPerMember: 10,
				MemberLimits: &reliantv1.MachinePoolMemberLimits{ByMachine: map[string]*reliantv1.MachinePoolMemberLimit{"d-box": {MaxRuns: 3}}},
			}}}
			mux := http.NewServeMux()
			mux.Handle(reliantv1connect.NewDaemonRegistryServiceHandler(memberLimitsResponseRegistry{fakeRegistry: fake, limits: tc.limits}))
			srv := httptest.NewServer(mux)
			defer srv.Close()
			t.Setenv(cliconn.EnvServerURL, srv.URL)
			t.Setenv(cliconn.EnvToken, "rlat_login")
			t.Setenv(daemonpolicy.AgentShellEnv, "")

			out, err := executeRoot(t, "machine", "pool", "put", "pipeline", "--member-limit", tc.flag)
			assert.ErrorContains(t, err, tc.want)
			assert.NotContains(t, out, "own limit for")
			require.Len(t, fake.puts, 1)
		})
	}
}

func TestMachinePoolMemberLimits(t *testing.T) {
	isolateControlPlaneEnv(t)
	fake := &fakeRegistry{
		labels: map[string]map[string]string{"d-box": {"pool": "pipeline"}},
		pools: map[string]*reliantv1.MachinePoolSpec{"pipeline": {
			Name: "pipeline", Selector: map[string]string{"pool": "pipeline"}, MaxRunsPerMember: 10, MemberIdleTimeout: "10m",
			MemberLimits: &reliantv1.MachinePoolMemberLimits{ByMachine: map[string]*reliantv1.MachinePoolMemberLimit{"d-gone": {MaxRuns: 3}}},
		}},
	}
	mux := http.NewServeMux()
	mux.Handle(reliantv1connect.NewDaemonRegistryServiceHandler(fake))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(cliconn.EnvToken, "rlat_login")
	t.Setenv(daemonpolicy.AgentShellEnv, "")
	put := func(args ...string) (string, map[string]*reliantv1.MachinePoolMemberLimit) {
		t.Helper()
		out, err := executeRoot(t, append([]string{"machine", "pool", "put", "pipeline"}, args...)...)
		require.NoError(t, err)
		return out, fake.puts[len(fake.puts)-1].GetMemberLimits().GetByMachine()
	}

	// The machine named changes; the other entry stays.
	out, limits := put("--member-limit", "d-box=2:0")
	require.Len(t, limits, 2)
	assert.True(t, proto.Equal(&reliantv1.MachinePoolMemberLimit{MaxRuns: 2, ReservedSlots: proto.Uint32(0)}, limits["d-box"]))
	assert.Contains(t, out, "own limit for d-gone (not a member now): 3 run(s), 0 reserved")
	_, limits = put("--max-runs-per-member", "12")
	assert.Len(t, limits, 2)
	// An entry whose machine is gone is taken away by its id.
	_, limits = put("--member-limit", "d-gone=none", "--member-limit", "d-box=none")
	assert.Empty(t, limits)

	for _, bad := range []string{"d-box", "=2", "d-box=0", "d-box=2:", "d-box=2:x", "d-box=many"} {
		_, err := executeRoot(t, "machine", "pool", "put", "pipeline", "--member-limit", bad)
		assert.ErrorContains(t, err, "use <machine>=<runs>", bad)
	}
	_, err := executeRoot(t, "machine", "pool", "put", "pipeline", "--member-limit", "nope=2")
	assert.ErrorContains(t, err, `no machine "nope"`)
}
