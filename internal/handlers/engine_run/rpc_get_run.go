package engine_run

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

// GetRun reads one run through reliant.v1's RunService (Runs.GetRun), which
// checks the caller owns it, and joins Engine's record of it.
func (s *Service) GetRun(
	ctx context.Context,
	req *connect.Request[pb.GetRunRequest],
) (*connect.Response[pb.GetRunResponse], error) {
	_, orgID, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}
	run, err := s.readRun(ctx, orgID, req.Msg.GetRunId())
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&pb.GetRunResponse{Run: run}), nil
}

// readRun is the run runID as the caller in orgID may see it: one it owns
// (Runs.GetRun refuses any other as NotFound), that is a root run (a run's
// sub-workflows are its own business), and, when Engine started it, of
// orgID. Any other is NotFound, so its existence is not disclosed.
func (s *Service) readRun(ctx context.Context, orgID, runID string) (*pb.Run, error) {
	resp, err := s.deps.Runs.GetRun(ctx, connect.NewRequest(&reliantv1.GetRunRequest{RunId: runID}))
	if err != nil {
		return nil, err
	}
	v1 := resp.Msg.GetRun()
	if v1 == nil || v1.GetParentId() != "" {
		return nil, svcerr.NotFound("run")
	}
	view, found, err := s.deps.Records.GetEngineRun(ctx, runID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read run"))
	}
	if !found {
		// A run Engine did not start is no end user's.
		if _, bound := auth.EndUserID(ctx); bound {
			return nil, svcerr.NotFound("run")
		}
		return runFromV1(v1, nil), nil
	}
	if view.OrgID != orgID {
		return nil, svcerr.NotFound("run")
	}
	// A caller bound to an end user (its session token) sees only that end
	// user's runs. Runs.GetRun already refuses another's through authz (END
	// USERS); this is the same rule over Engine's own record.
	if bound, ok := auth.EndUserID(ctx); ok && view.EndUserID != bound {
		return nil, svcerr.NotFound("run")
	}
	return runFromV1(v1, &view), nil
}
