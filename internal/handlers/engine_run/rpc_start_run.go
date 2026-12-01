package engine_run

import (
	"context"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/engineadmission"
	"github.com/reliant-labs/reliant/internal/runstart"
	"github.com/reliant-labs/reliant/internal/store"
)

// StartRun starts a workflow for the app, through reliant.v1's RunService
// (Runs.Start), then records Engine's own half of the run (engine_runs).
//
// The idempotency key is reliant.v1's (internal/runstart), bound to THIS
// request (runstart.Options.Keyed): a retry that differs only in end_user or
// metadata is refused like any other different request. A replay records
// again, which keeps the first record: so a start whose record write failed
// is repaired by its retry.
//
// A new run is admitted first (Deps.Admission, internal/engineadmission): an
// org with no Engine rate, or a wallet that cannot cover a node execution, is
// refused with the reason before anything is created. Admission is asked
// after the caller's access and the Engine switch (admit), and only for a
// start the idempotency key has not already bound (runstart.Options.Admit):
// a replay answers with the run it started, even if the wallet has since run
// dry.
func (s *Service) StartRun(
	ctx context.Context,
	req *connect.Request[pb.StartRunRequest],
) (*connect.Response[pb.StartRunResponse], error) {
	userID, orgID, err := s.admit(ctx)
	if err != nil {
		return nil, err
	}
	if err := validate(req.Msg); err != nil {
		return nil, err
	}

	// An end-user session token never starts a run (D4), and the
	// interceptor's end-user allowlist never admits this rpc; refuse it here
	// too, so the rule does not rest on one list.
	if _, bound := auth.EndUserID(ctx); bound {
		return nil, svcerr.WithReason(svcerr.PermissionDenied(
			"an end-user session token cannot start a run; the app's backend starts it with its app key"),
			auth.ReasonEndUserSessionNotAllowed)
	}
	// end_user names the app's own id for the person the run is for. It is
	// resolved to Reliant Engine's end-user principal in the app's org
	// (created on first use) and the run's chat is attributed to it; the run,
	// and every run in that chat, inherits it (workflows_inherit_chat_org).
	// That attribution is what an end-user session token is scoped by.
	var endUserID string
	if ext := req.Msg.GetEndUser(); ext != "" {
		eu, err := s.deps.EndUsers.Resolve(ctx, orgID, ext)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to resolve end_user"))
		}
		endUserID = eu.ID
	}
	start := &reliantv1.StartRunRequest{
		Workflow:       req.Msg.GetWorkflow(),
		Inputs:         req.Msg.GetInputs(),
		IdempotencyKey: req.Msg.IdempotencyKey,
	}
	run, err := s.deps.Runs.Start(ctx, start, runstart.Options{
		Keyed:     req.Msg,
		NoMachine: req.Msg.GetCompute().GetNoMachine(),
		DaemonID:  req.Msg.GetCompute().GetDaemonId(),
		EndUserID: endUserID,
		Admit: func(ctx context.Context) error {
			if err := s.deps.Admission.Admit(ctx, orgID); err != nil {
				return svcerr.Wrap(engineadmission.ServiceError(err))
			}
			return nil
		},
	})
	if err != nil {
		return nil, err
	}
	if run.GetId() == "" {
		return nil, svcerr.Internal("run was started but could not be read back")
	}

	rec := store.EngineRun{
		RunID:     run.GetId(),
		UserID:    userID,
		OrgID:     orgID,
		Workflow:  req.Msg.GetWorkflow(),
		EndUser:   req.Msg.GetEndUser(),
		Metadata:  req.Msg.GetMetadata(),
		CreatedAt: time.UnixMilli(run.GetCreatedAtMs()),
	}
	if run.GetCreatedAtMs() <= 0 {
		rec.CreatedAt = time.Now()
	}
	// The run exists whether or not the caller is still waiting: record it
	// regardless.
	if err := s.deps.Records.RecordEngineRun(context.WithoutCancel(ctx), rec); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("run was started but could not be recorded; retry with the same idempotency_key"))
	}
	view := store.EngineRunView{EngineRun: rec, EndUserID: endUserID}
	return connect.NewResponse(&pb.StartRunResponse{Run: runFromV1(run, &view)}), nil
}
