package daemon_registry

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/machinepool"
)

// PutMachinePool creates the caller's pool of that name or replaces its
// definition. Members are not written: they are the caller's machines whose
// labels match the selector.
//
// reserved_slots and reserved_min_priority are the exception to "replaces":
// a client that predates them sends them absent, and absent keeps what the
// pool stores (none, for a new pool), so an older CLI's put never clears a
// reservation it cannot see.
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
	if spec.ReservedSlots == nil || spec.ReservedMinPriority == nil {
		current, err := s.deps.Pools.GetMachinePoolByName(ctx, userID, pool.Name)
		switch {
		case err == nil:
			pool.ReservedSlots, pool.ReservedMinPriority = current.ReservedSlots, current.ReservedMinPriority
		case !errors.Is(err, core.ErrMachinePoolNotFound):
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the machine pool"))
		}
	}
	if spec.ReservedSlots != nil {
		pool.ReservedSlots = int(spec.GetReservedSlots())
	}
	if spec.ReservedMinPriority != nil {
		pool.ReservedMinPriority = int(spec.GetReservedMinPriority())
	}
	if err := machinepool.NormalizeSpec(pool); err != nil {
		return nil, err
	}
	stored, err := s.deps.Pools.PutMachinePool(ctx, pool, uuid.NewString(), time.Now().UTC())
	if errors.Is(err, core.ErrInvalidMachinePoolReservation) {
		// A concurrent put changed the stored reservation after it was read.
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
