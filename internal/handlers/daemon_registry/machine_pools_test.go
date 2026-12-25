package daemon_registry_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/reliant-labs/forge/pkg/tdd"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	daemon_registry "github.com/reliant-labs/reliant/internal/handlers/daemon_registry"
	"github.com/reliant-labs/reliant/internal/machinepool"
	"github.com/reliant-labs/reliant/pkg/config"
)

func TestSetMachineLabels(t *testing.T) {
	t.Parallel()
	var stored map[string]string
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{
		Pools: &daemon_registry.MockPools{
			SetDaemonLabelsFunc: func(_ context.Context, userID, id string, labels map[string]string) (bool, error) {
				if userID != "test-user" || id != "d-1" {
					return false, nil
				}
				stored = labels
				return true, nil
			},
		},
		Repo: &daemon_registry.MockRepository{
			GetDaemonFunc: func(context.Context, string) (*db.Daemon, error) {
				return &db.Daemon{ID: "d-1", UserID: "test-user", Labels: stored}, nil
			},
		},
	}))
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.SetMachineLabelsRequest, pb.SetMachineLabelsResponse]{
		{Name: "unauthenticated", Req: connect.NewRequest(&pb.SetMachineLabelsRequest{DaemonId: "d-1"}), Ctx: context.Background(), WantErr: connect.CodeUnauthenticated},
		{Name: "no daemon id", Req: connect.NewRequest(&pb.SetMachineLabelsRequest{}), Ctx: personContext(t), WantErr: connect.CodeInvalidArgument},
		{Name: "a label that is not a slug", Req: connect.NewRequest(&pb.SetMachineLabelsRequest{DaemonId: "d-1", Labels: map[string]string{"Pool": "CI CD"}}), Ctx: personContext(t), WantErr: connect.CodeInvalidArgument},
		{Name: "not the caller's machine", Req: connect.NewRequest(&pb.SetMachineLabelsRequest{DaemonId: "other", Labels: map[string]string{"pool": "cicd"}}), Ctx: personContext(t), WantErr: connect.CodeNotFound},
		{
			Name: "labels are stored and returned",
			Req:  connect.NewRequest(&pb.SetMachineLabelsRequest{DaemonId: "d-1", Labels: map[string]string{"pool": "cicd"}}),
			Ctx:  personContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.SetMachineLabelsResponse]) {
				if got := resp.Msg.GetDaemon().GetLabels()["pool"]; got != "cicd" {
					t.Fatalf("labels = %v", resp.Msg.GetDaemon().GetLabels())
				}
			},
		},
	}, svc.SetMachineLabels)
}

func TestPutAndListMachinePools(t *testing.T) {
	t.Parallel()
	var put *core.MachinePool
	pools := &daemon_registry.MockPools{
		PutMachinePoolFunc: func(_ context.Context, p *core.MachinePool, _ string, _ time.Time) (*core.MachinePool, error) {
			copied := *p
			copied.ID = "pool-1"
			put = &copied
			return put, nil
		},
		ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) {
			return []*core.MachinePool{put}, nil
		},
		GetMachinePoolByNameFunc: func(context.Context, string, string) (*core.MachinePool, error) {
			if put == nil {
				return nil, core.ErrMachinePoolNotFound
			}
			return put, nil
		},
		ListMachinePoolMembersFunc: func(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
			return []core.MachinePoolMemberRow{{DaemonID: "d-1", Name: "cicd", Phase: "connected", LiveRuns: 2}}, nil
		},
	}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{Repo: &daemon_registry.MockRepository{}, Pools: pools}))
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.PutMachinePoolRequest, pb.PutMachinePoolResponse]{
		{Name: "no pool", Req: connect.NewRequest(&pb.PutMachinePoolRequest{}), Ctx: personContext(t), WantErr: connect.CodeInvalidArgument},
		{Name: "bad name", Req: connect.NewRequest(&pb.PutMachinePoolRequest{Pool: &pb.MachinePoolSpec{Name: "CI CD"}}), Ctx: personContext(t), WantErr: connect.CodeInvalidArgument},
		{Name: "min above max", Req: connect.NewRequest(&pb.PutMachinePoolRequest{Pool: &pb.MachinePoolSpec{Name: "cicd", MinMembers: 3, MaxMembers: 2}}), Ctx: personContext(t), WantErr: connect.CodeInvalidArgument},
		{
			Name: "a pool with no selector selects pool=<name>, and shows its members",
			Req:  connect.NewRequest(&pb.PutMachinePoolRequest{Pool: &pb.MachinePoolSpec{Name: "cicd", MinMembers: 2, MaxRunsPerMember: 6}}),
			Ctx:  personContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.PutMachinePoolResponse]) {
				p := resp.Msg.GetPool()
				if p.GetSpec().GetSelector()["pool"] != "cicd" || put.UserID != "test-user" || put.MaxRunsPerMember != 6 {
					t.Fatalf("stored %+v, returned %+v", put, p.GetSpec())
				}
				if len(p.GetMembers()) != 1 || p.GetMembers()[0].GetLiveRuns() != 2 {
					t.Fatalf("members = %+v", p.GetMembers())
				}
				if len(p.GetWarnings()) != 1 {
					t.Fatalf("warnings = %v, want the unmet min_members", p.GetWarnings())
				}
			},
		},
	}, svc.PutMachinePool)
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.ListMachinePoolsRequest, pb.ListMachinePoolsResponse]{
		{Name: "unauthenticated", Req: connect.NewRequest(&pb.ListMachinePoolsRequest{}), Ctx: context.Background(), WantErr: connect.CodeUnauthenticated},
		{
			Name: "lists the caller's pools",
			Req:  connect.NewRequest(&pb.ListMachinePoolsRequest{}),
			Ctx:  personContext(t),
			Check: func(t *testing.T, resp *connect.Response[pb.ListMachinePoolsResponse]) {
				if len(resp.Msg.GetPools()) != 1 || resp.Msg.GetPools()[0].GetId() != "pool-1" {
					t.Fatalf("pools = %+v", resp.Msg.GetPools())
				}
			},
		},
	}, svc.ListMachinePools)
}

func TestDeleteMachinePool(t *testing.T) {
	t.Parallel()
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{
		Pools: &daemon_registry.MockPools{
			DeleteMachinePoolByNameFunc: func(_ context.Context, _, name string) error {
				switch name {
				case "used":
					return core.ErrMachinePoolInUse
				case "gone":
					return core.ErrMachinePoolNotFound
				}
				return nil
			},
		},
	}))
	tdd.RunRPCCases(t, []tdd.RPCCase[pb.DeleteMachinePoolRequest, pb.DeleteMachinePoolResponse]{
		{Name: "no name", Req: connect.NewRequest(&pb.DeleteMachinePoolRequest{}), Ctx: personContext(t), WantErr: connect.CodeInvalidArgument},
		{Name: "a trigger runs on it", Req: connect.NewRequest(&pb.DeleteMachinePoolRequest{Name: "used"}), Ctx: personContext(t), WantErr: connect.CodeFailedPrecondition},
		{Name: "missing", Req: connect.NewRequest(&pb.DeleteMachinePoolRequest{Name: "gone"}), Ctx: personContext(t), WantErr: connect.CodeNotFound},
		{Name: "deleted", Req: connect.NewRequest(&pb.DeleteMachinePoolRequest{Name: "cicd"}), Ctx: personContext(t), Check: func(*testing.T, *connect.Response[pb.DeleteMachinePoolResponse]) {}},
	}, svc.DeleteMachinePool)
}

// recordingIdleTimeouts records the idle timeouts set at the control plane.
type recordingIdleTimeouts struct{ set map[string]string }

func (r *recordingIdleTimeouts) SetDaemonIdleTimeout(_ context.Context, _, daemonID, idleTimeout string) error {
	r.set[daemonID] = idleTimeout
	return nil
}

// A pool's members sleep on its member_idle_timeout: writing the pool sets
// every managed member's, and labelling a machine into a pool sets that
// machine's. A machine in two pools takes the shorter; a machine in none, or
// a self-hosted one (it never sleeps), is left alone.
func TestPoolMembersTakeTheMemberIdleTimeout(t *testing.T) {
	auth.SetUserJWT("test-user", "jwt-test-user")
	managed, selfHosted := "managed", "self_hosted"
	daemons := []*db.Daemon{
		{ID: "d-ci", DaemonType: &managed, Labels: map[string]string{"pool": "cicd"}},
		{ID: "d-both", DaemonType: &managed, Labels: map[string]string{"pool": "cicd", "gpu": "yes"}},
		{ID: "d-none", DaemonType: &managed, Labels: map[string]string{"pool": "other"}},
		{ID: "d-local", DaemonType: &selfHosted, Labels: map[string]string{"pool": "cicd"}},
	}
	pools := []*core.MachinePool{
		{ID: "p-ci", Name: "cicd", Selector: map[string]string{"pool": "cicd"}, MemberIdleTimeout: "10m"},
		{ID: "p-gpu", Name: "gpu", Selector: map[string]string{"gpu": "yes"}, MemberIdleTimeout: "5m"},
	}
	repo := &daemon_registry.MockRepository{
		ListDaemonsByUserIDFunc: func(context.Context, string) ([]*db.Daemon, error) { return daemons, nil },
		GetDaemonFunc:           func(_ context.Context, id string) (*db.Daemon, error) { return &db.Daemon{ID: id}, nil },
	}
	poolStore := &daemon_registry.MockPools{
		PutMachinePoolFunc: func(_ context.Context, p *core.MachinePool, _ string, _ time.Time) (*core.MachinePool, error) {
			return p, nil
		},
		ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) {
			return pools, nil
		},
		GetMachinePoolByNameFunc: func(_ context.Context, _, name string) (*core.MachinePool, error) {
			for _, p := range pools {
				if p.Name == name {
					return p, nil
				}
			}
			return nil, core.ErrMachinePoolNotFound
		},
		ListMachinePoolMembersFunc: func(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
			return nil, nil
		},
		SetDaemonLabelsFunc: func(context.Context, string, string, map[string]string) (bool, error) { return true, nil },
	}
	set := &recordingIdleTimeouts{set: map[string]string{}}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{Repo: repo, Pools: poolStore, IdleTimeouts: set}))

	if _, err := svc.PutMachinePool(personContext(t), connect.NewRequest(&pb.PutMachinePoolRequest{
		Pool: &pb.MachinePoolSpec{Name: "cicd", MemberIdleTimeout: "10m"},
	})); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"d-ci": "10m", "d-both": "5m"}
	if len(set.set) != len(want) || set.set["d-ci"] != "10m" || set.set["d-both"] != "5m" {
		t.Fatalf("after PutMachinePool: set %v, want %v", set.set, want)
	}

	set.set = map[string]string{}
	if _, err := svc.SetMachineLabels(personContext(t), connect.NewRequest(&pb.SetMachineLabelsRequest{
		DaemonId: "d-ci", Labels: map[string]string{"pool": "cicd"},
	})); err != nil {
		t.Fatal(err)
	}
	if len(set.set) != 1 || set.set["d-ci"] != "10m" {
		t.Fatalf("after SetMachineLabels: set %v, want only d-ci at 10m", set.set)
	}
}

// PutMachinePool's reservation: present sets it (0 clears), absent keeps what
// the pool stores (an older client sends it absent), an invalid one is
// refused with what to change, and ListMachinePools always reports both.
func TestPutMachinePoolReservedSlots(t *testing.T) {
	t.Parallel()
	stored := map[string]*core.MachinePool{}
	pools := &daemon_registry.MockPools{
		GetMachinePoolByNameFunc: func(_ context.Context, _, name string) (*core.MachinePool, error) {
			if p, ok := stored[name]; ok {
				copied := *p
				return &copied, nil
			}
			return nil, core.ErrMachinePoolNotFound
		},
		PutMachinePoolFunc: func(_ context.Context, p *core.MachinePool, _ string, _ time.Time) (*core.MachinePool, error) {
			copied := *p
			if current := stored[p.Name]; current != nil {
				if p.KeepReservedSlots {
					copied.ReservedSlots = current.ReservedSlots
				}
				if p.KeepReservedMinPriority {
					copied.ReservedMinPriority = current.ReservedMinPriority
				}
				if p.KeepMemberLimits {
					copied.MemberLimits = current.MemberLimits
				}
			}
			if err := machinepool.ValidateReservation(&copied); err != nil {
				return nil, err
			}
			copied.ID = "pool-" + p.Name
			stored[p.Name] = &copied
			return &copied, nil
		},
		ListMachinePoolMembersFunc: func(context.Context, *core.MachinePool, string) ([]core.MachinePoolMemberRow, error) {
			return []core.MachinePoolMemberRow{{DaemonID: "d-1", Phase: "connected"}}, nil
		},
		ListMachinePoolsForUserFunc: func(context.Context, string) ([]*core.MachinePool, error) {
			return []*core.MachinePool{stored["pipeline"]}, nil
		},
	}
	svc := daemon_registry.NewTestDaemonRegistry(t, daemon_registry.WithDaemonRegistryDeps(daemon_registry.Deps{
		Logger: slog.New(slog.DiscardHandler), Config: &config.Config{}, Mirror: &daemon_registry.MockMirror{},
		Repo: &daemon_registry.MockRepository{}, Pools: pools,
	}))
	put := func(spec *pb.MachinePoolSpec) (*pb.MachinePoolSpec, error) {
		spec.Name = "pipeline"
		resp, err := svc.PutMachinePool(personContext(t), connect.NewRequest(&pb.PutMachinePoolRequest{Pool: spec}))
		if err != nil {
			return nil, err
		}
		return resp.Msg.GetPool().GetSpec(), nil
	}
	reservation := func(spec *pb.MachinePoolSpec) [2]int64 {
		return [2]int64{int64(spec.GetReservedSlots()), int64(spec.GetReservedMinPriority())}
	}

	// A new pool without the fields reserves nothing, and says so.
	got, err := put(&pb.MachinePoolSpec{MaxRunsPerMember: 10})
	if err != nil || got.ReservedSlots == nil || got.ReservedMinPriority == nil || reservation(got) != [2]int64{0, 0} {
		t.Fatalf("new pool = %v, %v; want reserved_slots and reserved_min_priority set to 0", got, err)
	}
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 10, ReservedSlots: proto.Uint32(2), ReservedMinPriority: proto.Int32(10)}); err != nil || reservation(got) != [2]int64{2, 10} {
		t.Fatalf("reserve 2 for >= 10 = %v, %v", got, err)
	}
	// An older client's put (no reservation fields) keeps it.
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 12}); err != nil || reservation(got) != [2]int64{2, 10} || got.GetMaxRunsPerMember() != 12 {
		t.Fatalf("put without the fields = %v, %v; want the reservation kept", got, err)
	}
	// One field alone keeps the other.
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 12, ReservedMinPriority: proto.Int32(5)}); err != nil || reservation(got) != [2]int64{2, 5} {
		t.Fatalf("put of reserved_min_priority alone = %v, %v", got, err)
	}

	// member_limits: absent keeps, present replaces, empty clears; members show theirs.
	own := &pb.MachinePoolMemberLimits{ByMachine: map[string]*pb.MachinePoolMemberLimit{"d-1": {MaxRuns: 4, ReservedSlots: proto.Uint32(1)}}}
	if got.GetMemberLimits() == nil || len(got.GetMemberLimits().GetByMachine()) != 0 {
		t.Fatalf("no member limits = %v, want the field set and empty", got.GetMemberLimits())
	}
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 12, MemberLimits: own}); err != nil || !proto.Equal(got.GetMemberLimits(), own) {
		t.Fatalf("put of member_limits = %v, %v", got, err)
	}
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 12}); err != nil || !proto.Equal(got.GetMemberLimits(), own) {
		t.Fatalf("put without member_limits = %v, %v; want them kept", got, err)
	}
	listed, err := svc.ListMachinePools(personContext(t), connect.NewRequest(&pb.ListMachinePoolsRequest{}))
	if err != nil || listed.Msg.GetPools()[0].GetMembers()[0].GetMaxRuns() != 4 || listed.Msg.GetPools()[0].GetMembers()[0].GetReservedSlots() != 1 {
		t.Fatalf("listed = %v, %v; want d-1 at 4 runs with 1 reserved", listed, err)
	}
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 12, MemberLimits: &pb.MachinePoolMemberLimits{}}); err != nil || len(got.GetMemberLimits().GetByMachine()) != 0 {
		t.Fatalf("put of empty member_limits = %v, %v; want them cleared", got, err)
	}

	for name, tc := range map[string]struct {
		spec *pb.MachinePoolSpec
		want string
	}{
		"no run limit":            {&pb.MachinePoolSpec{ReservedSlots: proto.Uint32(1), ReservedMinPriority: proto.Int32(1)}, "needs max_runs_per_member"},
		"every slot reserved":     {&pb.MachinePoolSpec{MaxRunsPerMember: 2, ReservedSlots: proto.Uint32(2), ReservedMinPriority: proto.Int32(1)}, "must be below max_runs_per_member (2)"},
		"no priority to use them": {&pb.MachinePoolSpec{MaxRunsPerMember: 4, ReservedSlots: proto.Uint32(1), ReservedMinPriority: proto.Int32(0)}, "reserved_min_priority of at least 1"},
		// The stored reservation (2) no longer fits a limit an older client lowered.
		"kept reservation no longer fits": {&pb.MachinePoolSpec{MaxRunsPerMember: 2}, "must be below max_runs_per_member (2)"},
	} {
		_, err := put(tc.spec)
		if svcerr.Code(err) != connect.CodeInvalidArgument || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: PutMachinePool = %v, want InvalidArgument containing %q", name, err, tc.want)
		}
	}

	// 0 clears it.
	if got, err = put(&pb.MachinePoolSpec{MaxRunsPerMember: 12, ReservedSlots: proto.Uint32(0)}); err != nil || got.GetReservedSlots() != 0 {
		t.Fatalf("clear = %v, %v", got, err)
	}
	list, err := svc.ListMachinePools(personContext(t), connect.NewRequest(&pb.ListMachinePoolsRequest{}))
	if err != nil || len(list.Msg.GetPools()) != 1 {
		t.Fatalf("ListMachinePools = %v, %v", list, err)
	}
	if spec := list.Msg.GetPools()[0].GetSpec(); spec.ReservedSlots == nil || spec.ReservedMinPriority == nil {
		t.Fatalf("ListMachinePools spec = %v; want both reservation fields set", spec)
	}
}
