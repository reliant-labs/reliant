package daemon_registry

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/proto"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepool"
)

// PutMachinePool creates the caller's pool of that name or replaces its
// definition. Members are not written: they are the caller's machines whose
// labels match the selector.
//
// reserved_slots, reserved_min_priority and member_limits are the exception to
// "replaces": a client that predates them sends them absent, and absent keeps
// what the pool stores (none, for a new pool), so an older CLI's put never
// clears a reservation or a machine's limits it cannot see.
func (s *Service) PutMachinePool(
	ctx context.Context,
	req *connect.Request[pb.PutMachinePoolRequest],
) (*connect.Response[pb.PutMachinePoolResponse], error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return nil, svcerr.ErrUnauthenticated
	}
	if err := s.requirePoolWriter(ctx, "define a machine pool"); err != nil {
		return nil, err
	}
	spec := req.Msg.GetPool()
	if spec == nil {
		return nil, svcerr.InvalidArgument("pool is required")
	}
	pool := &core.MachinePool{
		UserID:            userID,
		Name:              spec.GetName(),
		Selector:          spec.GetSelector(),
		MinMembers:        int(spec.GetMinMembers()),
		MaxMembers:        int(spec.GetMaxMembers()),
		MemberSize:        spec.GetMemberSize(),
		MaxRunsPerMember:  int(spec.GetMaxRunsPerMember()),
		MemberIdleTimeout: spec.GetMemberIdleTimeout(),
	}
	pool.KeepReservedSlots = spec.ReservedSlots == nil
	pool.KeepReservedMinPriority = spec.ReservedMinPriority == nil
	if spec.ReservedSlots != nil {
		pool.ReservedSlots = int(spec.GetReservedSlots())
	}
	if spec.ReservedMinPriority != nil {
		pool.ReservedMinPriority = int(spec.GetReservedMinPriority())
	}
	pool.KeepMemberLimits = spec.MemberLimits == nil
	pool.MemberLimits = memberLimitsFromProto(spec.GetMemberLimits())
	if err := machinepool.NormalizeSpec(pool); err != nil {
		return nil, err
	}
	stored, err := s.deps.Pools.PutMachinePool(ctx, pool, uuid.NewString(), time.Now().UTC())
	if errors.Is(err, core.ErrInvalidMachinePoolReservation) {
		// The effective reservation must fit the new run limit.
		return nil, svcerr.InvalidArgument(err.Error())
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to write the machine pool"))
	}
	s.applyMemberIdleTimeouts(ctx, userID, nil)
	out, err := s.poolToProto(ctx, stored)
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.PutMachinePoolResponse{Pool: out}), nil
}

// memberLimitsFromProto is the stored form of a pool's limits for single
// machines, nil for none.
func memberLimitsFromProto(in *pb.MachinePoolMemberLimits) map[string]core.MachinePoolMemberLimit {
	if len(in.GetByMachine()) == 0 {
		return nil
	}
	out := make(map[string]core.MachinePoolMemberLimit, len(in.GetByMachine()))
	for id, l := range in.GetByMachine() {
		own := core.MachinePoolMemberLimit{MaxRuns: int(l.GetMaxRuns())}
		if l.ReservedSlots != nil {
			reserved := int(l.GetReservedSlots())
			own.ReservedSlots = &reserved
		}
		out[id] = own
	}
	return out
}

// memberLimitsToProto is memberLimitsFromProto's inverse; never nil, so a
// reader tells "none" from a server that predates the field.
func memberLimitsToProto(in map[string]core.MachinePoolMemberLimit) *pb.MachinePoolMemberLimits {
	out := &pb.MachinePoolMemberLimits{ByMachine: make(map[string]*pb.MachinePoolMemberLimit, len(in))}
	for id, own := range in {
		l := &pb.MachinePoolMemberLimit{MaxRuns: uint32(own.MaxRuns)}
		if own.ReservedSlots != nil {
			l.ReservedSlots = proto.Uint32(uint32(*own.ReservedSlots))
		}
		out.ByMachine[id] = l
	}
	return out
}
