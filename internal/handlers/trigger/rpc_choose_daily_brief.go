package trigger

import (
	"context"
	"strings"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/logging"
)

// ChooseDailyBrief records the caller's answer to the brief: on creates
// their default brief trigger unless they have one, off records that they
// turned it off.
func (s *Service) ChooseDailyBrief(
	ctx context.Context,
	req *connect.Request[reliantv1.ChooseDailyBriefRequest],
) (*connect.Response[reliantv1.ChooseDailyBriefResponse], error) {
	userID := auth.MustGetUserID(ctx)
	if !req.Msg.GetOn() {
		if err := s.recordBriefChoice(ctx, userID, BriefChoiceOff); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("could not record that the daily brief is off"))
		}
		return connect.NewResponse(&reliantv1.ChooseDailyBriefResponse{}), nil
	}
	projectID := strings.TrimSpace(req.Msg.GetProjectId())
	if projectID == "" {
		return nil, svcerr.InvalidArgument("project_id is required to turn the daily brief on")
	}
	existing, err := s.briefTrigger(ctx, userID)
	if err != nil {
		return nil, triggerDBError("list triggers", err)
	}
	out := &reliantv1.ChooseDailyBriefResponse{}
	if existing != nil {
		out.Trigger = s.render(ctx, existing)
	} else if out.Trigger, err = s.createBrief(ctx, userID, projectID, req.Msg.GetTimezone()); err != nil {
		return nil, err
	} else {
		out.Created = true
	}
	if err := s.recordBriefChoice(ctx, userID, BriefChoiceOn); err != nil {
		logging.WarnContext(ctx, "could not record that the daily brief is on", "error", err)
	}
	return connect.NewResponse(out), nil
}
