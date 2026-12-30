package run

import (
	"context"

	"github.com/reliant-labs/reliant/internal/rundiagnostics"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/store"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// GetRun returns one run's current state.
func (s *Service) GetRun(
	ctx context.Context,
	req *connect.Request[reliantv1.GetRunRequest],
) (*connect.Response[reliantv1.GetRunResponse], error) {
	userID := auth.MustGetUserID(ctx)

	run, chat, err := s.runOwnedBy(ctx, userID, req.Msg.RunId)
	if err != nil {
		return nil, err
	}

	rows, err := s.deps.Repo.ListRunNodeExecutions(ctx, run.ID, rundiagnostics.RecordLimit+1)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read run nodes"))
	}
	truncated := len(rows) > rundiagnostics.RecordLimit
	if truncated {
		rows = rows[:rundiagnostics.RecordLimit]
	}
	used, err := s.deps.Repo.SumRunCommandUsage(ctx, run.ID)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read what the run's commands used"))
	}
	resp := &reliantv1.GetRunResponse{
		Run: runToProto(run), Nodes: rundiagnostics.Nodes(rows), NodesTruncated: truncated,
		Usage: rundiagnostics.CommandUsage(used),
	}
	// The activity is the chat's, so only its root run has one.
	if run.ParentID == nil && chat.Activity != nil {
		resp.Run.Activity = reliantv1.ChatActivity(*chat.Activity)
	}
	if s.deps.CarryRuns != nil {
		rec, found, err := s.deps.CarryRuns.GetCarryRun(ctx, run.ID)
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the run's carry"))
		}
		if found {
			resp.Carry = runCarryToProto(rec)
		}
	}
	return connect.NewResponse(resp), nil
}

// runCarryToProto is a run's carry record on the wire. A value that cannot
// be a Struct (never, for JSON objects) is left unset.
func runCarryToProto(r store.CarryRun) *reliantv1.RunCarry {
	out := &reliantv1.RunCarry{
		TriggerId: r.TriggerID, RevisionIn: r.RevisionIn, RevisionOut: r.RevisionOut,
		Outcome: r.Outcome, Note: r.Note, SavedAt: timestamppb.New(r.CreatedAt),
	}
	if r.CarryIn != nil {
		out.CarryIn, _ = structpb.NewStruct(r.CarryIn)
	}
	if r.CarryOut != nil {
		out.CarryOut, _ = structpb.NewStruct(r.CarryOut)
	}
	return out
}
