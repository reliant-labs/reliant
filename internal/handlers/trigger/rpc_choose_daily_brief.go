package trigger

import (
	"context"
	"strings"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ChooseDailyBrief adapts released clients to the workflow's ordinary activation.
func (s *Service) ChooseDailyBrief(ctx context.Context, req *connect.Request[reliantv1.ChooseDailyBriefRequest]) (*connect.Response[reliantv1.ChooseDailyBriefResponse], error) {
	userID := auth.MustGetUserID(ctx)
	release, err := s.deps.DefaultDecisions.HoldDefaultTriggers(ctx, userID)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	defer release()
	defaults, err := s.defaultsOfWorkflow("builtin://daily-brief")
	if err != nil {
		return nil, err
	}
	if len(defaults) != 1 {
		return nil, svcerr.Internal("daily brief declaration is unavailable")
	}
	d := defaults[0]
	mine, err := s.deps.Triggers.ListTriggersForUser(ctx, core.TriggerFilters{UserID: userID})
	if err != nil {
		return nil, triggerDBError("list triggers", err)
	}
	out := &reliantv1.ChooseDailyBriefResponse{}
	if !req.Msg.GetOn() {
		for _, t := range mine {
			if !sameWorkflowRef(t.Workflow, d.ref) {
				continue
			}
			owned, err := s.ownedTrigger(ctx, t.ID)
			if err != nil {
				return nil, err
			}
			if owned.Enabled {
				if _, err := s.setTriggerEnabled(ctx, owned, false); err != nil {
					return nil, err
				}
			}
		}
		if err := s.markDefault(ctx, userID, d.offKey()); err != nil {
			return nil, err
		}
		return connect.NewResponse(out), nil
	}
	projectID := strings.TrimSpace(req.Msg.GetProjectId())
	if projectID == "" {
		return nil, svcerr.InvalidArgument("project_id is required to turn the daily brief on")
	}
	if _, err := s.deps.Projects.GetProjectWithUserCheck(ctx, projectID, userID); err != nil {
		return nil, triggerDBError("get project", err)
	}
	for _, t := range mine {
		if !sameWorkflowRef(t.Workflow, d.ref) {
			continue
		}
		owned, err := s.ownedTrigger(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		out.Trigger = s.render(ctx, owned)
		break
	}
	if out.Trigger == nil {
		msg := &reliantv1.EnableWorkflowRequest{Workflow: d.ref, ProjectId: projectID, NoMachine: true, NamePrefix: d.title}
		def, err := s.workflowActivationDefinition(d.trigger, msg, d.title+" · "+d.trigger.GetName(), nil)
		if err != nil {
			return nil, err
		}
		// Honor the legacy client's zone without requiring a new settings writer.
		if zone := req.Msg.GetTimezone(); triggerspec.KnownTimezone(zone) {
			def.GetSchedule().Timezone = zone
		}
		created, err := s.CreateTrigger(ctx, connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: def}))
		if err != nil {
			return nil, err
		}
		out.Trigger, out.Created = created.Msg.GetTrigger(), true
	}
	if err := s.markDefault(ctx, userID, d.onKey()); err != nil {
		return nil, err
	}
	return connect.NewResponse(out), nil
}
