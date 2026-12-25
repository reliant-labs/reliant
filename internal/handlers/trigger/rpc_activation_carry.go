package trigger

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/store"
)

// ActivationCarries reads and resets an activation's carry (Workflow.carry).
// The generated store.WorkflowCarryExtStore satisfies it.
type ActivationCarries interface {
	GetActivationCarry(ctx context.Context, triggerID string) (store.ActivationCarry, error)
	ResetActivationCarry(ctx context.Context, triggerID string, expected int64, by string) (store.ActivationCarry, error)
}

// GetActivationCarry returns what an owned trigger's runs carry from one run
// to the next: a person's read, from the automation's page (a run reads its
// own as `previous`).
func (s *Service) GetActivationCarry(
	ctx context.Context,
	req *connect.Request[reliantv1.GetActivationCarryRequest],
) (*connect.Response[reliantv1.GetActivationCarryResponse], error) {
	if automationpolicy.ActorFrom(ctx).ChatID != "" {
		return nil, svcerr.PermissionDenied("only a person can read an automation's carry, from the automation's page")
	}
	trigger, err := s.ownedTrigger(ctx, req.Msg.GetTriggerId())
	if err != nil {
		return nil, err
	}
	if s.deps.Carries == nil {
		return nil, svcerr.Unavailable("activation carry is not available in this deployment")
	}
	c, err := s.deps.Carries.GetActivationCarry(ctx, trigger.ID)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out, err := activationCarryOut(c)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&reliantv1.GetActivationCarryResponse{Carry: out}), nil
}

// ResetActivationCarry empties an owned trigger's carry at the revision the
// person read: a person's act, never an agent's (an agent's call carries
// the chat it acts in).
func (s *Service) ResetActivationCarry(
	ctx context.Context,
	req *connect.Request[reliantv1.ResetActivationCarryRequest],
) (*connect.Response[reliantv1.ResetActivationCarryResponse], error) {
	if automationpolicy.ActorFrom(ctx).ChatID != "" {
		return nil, svcerr.PermissionDenied("only a person can reset an automation's carry, from the automation's page")
	}
	trigger, err := s.ownedTrigger(ctx, req.Msg.GetTriggerId())
	if err != nil {
		return nil, err
	}
	if s.deps.Carries == nil {
		return nil, svcerr.Unavailable("activation carry is not available in this deployment")
	}
	c, err := s.deps.Carries.ResetActivationCarry(ctx, trigger.ID, req.Msg.GetExpectedRevision(), auth.MustGetUserID(ctx))
	if errors.Is(err, store.ErrCarryConflict) {
		return nil, svcerr.Aborted("a run saved the carry after you read it: read it again, then reset")
	}
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out, err := activationCarryOut(c)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&reliantv1.ResetActivationCarryResponse{Carry: out}), nil
}

func activationCarryOut(c store.ActivationCarry) (*reliantv1.ActivationCarry, error) {
	values, err := structpb.NewStruct(c.Value)
	if err != nil {
		return nil, err
	}
	out := &reliantv1.ActivationCarry{
		TriggerId: c.TriggerID, Values: values, Revision: c.Revision, CarryVersion: c.CarryVersion,
		RunId: c.RunID, RunStatus: c.RunStatus, ResetBy: c.ResetBy,
	}
	if c.FinishedAt != nil {
		out.FinishedAt = timestamppb.New(*c.FinishedAt)
	}
	if c.ResetAt != nil {
		out.ResetAt = timestamppb.New(*c.ResetAt)
	}
	if !c.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(c.UpdatedAt)
	}
	return out, nil
}
