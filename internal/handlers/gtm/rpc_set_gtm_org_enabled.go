package gtm

import (
	"context"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// turnOnGtmAction names the act an admin check refuses, for its message.
const turnOnGtmAction = "turn GTM on or off for this organization"

// SetGtmOrgEnabled turns GTM on or off for the org: an owner or admin of it,
// signed in as a person, on a deployment that offers the switch
// (GtmConfig.all_orgs).
func (s *Service) SetGtmOrgEnabled(
	ctx context.Context,
	req *connect.Request[pb.SetGtmOrgEnabledRequest],
) (*connect.Response[pb.SetGtmOrgEnabledResponse], error) {
	orgID := req.Msg.GetOrgId()
	userID, err := s.orgCaller(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if err := orgs.RequireAdmin(ctx, userID, orgID, turnOnGtmAction); err != nil {
		return nil, err
	}
	if !s.deps.Gtm.GetAllOrgs() {
		return nil, svcerr.FailedPrecondition("this deployment does not let an organization turn GTM on itself")
	}
	got, err := s.deps.OrgFeatures.Set(ctx, orgfeatures.SetInput{
		OrgID:   orgID,
		Feature: featuregate.GTM,
		Enabled: req.Msg.GetEnabled(),
		UserID:  userID,
	})
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	s.deps.Logger.InfoContext(ctx, "gtm: an organization admin set GTM's switch",
		"org_id", orgID, "user_id", userID, "enabled", got.Enabled)
	return connect.NewResponse(&pb.SetGtmOrgEnabledResponse{Enablement: s.enablementPB(orgID, got)}), nil
}
