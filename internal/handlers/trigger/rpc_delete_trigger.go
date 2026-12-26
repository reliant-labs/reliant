package trigger

import (
	"context"

	"connectrpc.com/connect"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// DeleteTrigger removes the trigger and its schedule.
func (s *Service) DeleteTrigger(
	ctx context.Context,
	req *connect.Request[reliantv1.DeleteTriggerRequest],
) (*connect.Response[reliantv1.DeleteTriggerResponse], error) {
	trigger, err := s.ownedTrigger(ctx, req.Msg.Id)
	if err != nil {
		return nil, err
	}
	// The person's own delete is a no to the workflow's default triggers.
	if err := s.deleteTrigger(ctx, trigger, true); err != nil {
		return nil, err
	}
	return connect.NewResponse(&reliantv1.DeleteTriggerResponse{}), nil
}

// deleteTrigger removes trigger, which the caller owns, and its schedule.
// declined records that they do not want the workflow's default triggers
// turned on again (declineDefaults); it is false when a write is being undone.
func (s *Service) deleteTrigger(ctx context.Context, trigger *core.Trigger, declined bool) error {
	// Drop the schedule FIRST. A schedule outliving its row keeps firing for a
	// trigger nobody can see or stop; a row outliving its schedule merely
	// stops firing, and the next Sync fixes it.
	if s.deps.Syncer != nil && syncs(trigger.Kind) {
		if err := s.deps.Syncer.Delete(ctx, trigger.ID); err != nil {
			return triggerSyncError(err)
		}
	}
	if err := s.removeTriggerRow(ctx, trigger, declined); err != nil {
		return triggerDBError("delete trigger", err)
	}
	if s.managed(trigger) {
		s.retireAlerting(ctx, trigger.ID)
	}
	s.grants.releaseIfUnused(ctx, trigger.UserID, trigger.DaemonID)
	return nil
}

// removeTriggerRow deletes the row. When that is a person saying no to a
// default trigger, the record of it commits with the delete.
func (s *Service) removeTriggerRow(ctx context.Context, trigger *core.Trigger, declined bool) error {
	if declined {
		defaults, err := s.defaultsOfWorkflow(trigger.Workflow)
		if err != nil {
			return err
		}
		if len(defaults) > 0 {
			return s.writeTrigger(ctx, func(ctx context.Context) error {
				if err := s.declineDefaults(ctx, trigger.UserID, trigger.Workflow); err != nil {
					return err
				}
				return s.deps.Triggers.RemoveTrigger(ctx, trigger.ID)
			})
		}
	}
	return s.deps.Triggers.RemoveTrigger(ctx, trigger.ID)
}
