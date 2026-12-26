package daemon_registry

import (
	"context"
	"fmt"
	"math"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepool"
)

// ListMachinePools returns the caller's pools with their members as they are
// now.
func (s *Service) ListMachinePools(
	ctx context.Context,
	req *connect.Request[pb.ListMachinePoolsRequest],
) (*connect.Response[pb.ListMachinePoolsResponse], error) {
	_ = req
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return nil, svcerr.ErrUnauthenticated
	}
	pools, err := s.deps.Pools.ListMachinePoolsForUser(ctx, userID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list machine pools"))
	}
	resp := &pb.ListMachinePoolsResponse{Pools: make([]*pb.MachinePool, 0, len(pools))}
	for _, p := range pools {
		out, err := s.poolToProto(ctx, p)
		if err != nil {
			return nil, err
		}
		resp.Pools = append(resp.Pools, out)
	}
	return connect.NewResponse(resp), nil
}

// poolToProto renders a pool with its members. Members are read with no
// project: state and live runs are project-independent; the per-project
// catalog check is placement's, at launch.
func (s *Service) poolToProto(ctx context.Context, p *core.MachinePool) (*pb.MachinePool, error) {
	rows, err := s.deps.Pools.ListMachinePoolMembers(ctx, p, "")
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the pool's members"))
	}
	out := &pb.MachinePool{
		Id: p.ID,
		Spec: &pb.MachinePoolSpec{
			Name: p.Name, Selector: p.Selector,
			MinMembers: uint32(p.MinMembers), MaxMembers: uint32(p.MaxMembers),
			MemberSize: p.MemberSize, MaxRunsPerMember: uint32(p.MaxRunsPerMember),
			MemberIdleTimeout:   p.MemberIdleTimeout,
			ReservedSlots:       proto.Uint32(uint32(max(p.ReservedSlots, 0))),
			ReservedMinPriority: proto.Int32(int32(min(max(p.ReservedMinPriority, math.MinInt32), math.MaxInt32))),
			MemberLimits:        memberLimitsToProto(p.MemberLimits),
		},
		CreatedAt: timestamppb.New(p.CreatedAt),
		UpdatedAt: timestamppb.New(p.UpdatedAt),
	}
	usable := 0
	for _, r := range rows {
		maxRuns, reserved := p.LimitsOn(r.DaemonID)
		out.Members = append(out.Members, &pb.MachinePoolMember{
			DaemonId: r.DaemonID, Name: r.Name, State: r.Phase, LiveRuns: uint32(r.LiveRuns), Size: r.Size,
			MaxRuns: uint32(max(maxRuns, 0)), ReservedSlots: uint32(max(reserved, 0)),
		})
		if r.Phase != "failed" {
			usable++
		}
	}
	if len(rows) == 0 {
		out.Warnings = append(out.Warnings, "no machine has labels matching the selector, so runs on this pool wait")
	}
	if p.MinMembers > 0 && usable < p.MinMembers {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%d usable member(s); min_members is %d", usable, p.MinMembers))
	}
	waiting, err := s.waiting(ctx, p, time.Now())
	if err != nil {
		return nil, err
	}
	out.Waiting = waiting
	return out, nil
}

// waiting is the runs waiting for p's slots, in the order they will be
// placed (machinepool.Ordered): the waiters that count now
// (machinepool.Counted), each with its position, declared and effective
// priority, and what it is.
func (s *Service) waiting(ctx context.Context, p *core.MachinePool, now time.Time) ([]*pb.MachinePoolWaiter, error) {
	if s.deps.Queues == nil || p.MaxRunsPerMember <= 0 {
		return nil, nil
	}
	waiters, err := s.deps.Queues.ListMachinePoolWaiters(ctx, p.ID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to list the pool's waiting runs"))
	}
	var counted []machinepool.Waiter
	for _, w := range waiters {
		if machinepool.Counted(w, now) {
			counted = append(counted, w)
		}
	}
	ordered := machinepool.Ordered(counted, now)
	out := make([]*pb.MachinePoolWaiter, 0, len(ordered))
	for i, w := range ordered {
		out = append(out, &pb.MachinePoolWaiter{
			Position:          uint32(i + 1),
			Priority:          int32(w.Priority),
			EffectivePriority: int32(machinepool.EffectivePriority(w.Priority, w.EnqueuedAt, now)),
			EnqueuedAt:        timestamppb.New(w.EnqueuedAt),
			TriggerEventId:    w.TriggerEventID,
			TriggerId:         w.TriggerID,
			WorkflowId:        w.WorkflowID,
			Scope:             w.Scope,
			Workflow:          w.Workflow,
			ChatId:            w.ChatID,
		})
	}
	return out, nil
}
