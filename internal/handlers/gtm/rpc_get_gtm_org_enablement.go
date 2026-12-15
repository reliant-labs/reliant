package gtm

import (
	"context"
	"slices"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgfeatures"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// GetGtmOrgEnablement reports the org's GTM switch to any live member of it.
// It is not behind the GTM gate: it is how an admin of an org without GTM
// finds the switch, and it says only what that org's members may know.
func (s *Service) GetGtmOrgEnablement(
	ctx context.Context,
	req *connect.Request[pb.GetGtmOrgEnablementRequest],
) (*connect.Response[pb.GetGtmOrgEnablementResponse], error) {
	orgID := req.Msg.GetOrgId()
	userID, err := s.orgCaller(ctx, orgID)
	if err != nil {
		return nil, err
	}
	if err := orgs.RequireMember(ctx, userID, orgID); err != nil {
		return nil, err
	}
	got, err := s.deps.OrgFeatures.Get(ctx, featuregate.GTM, orgID)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	return connect.NewResponse(&pb.GetGtmOrgEnablementResponse{Enablement: s.enablementPB(orgID, got)}), nil
}

// orgCaller is the signed-in caller of an org switch rpc, once orgID is
// named and the switch is wired.
func (s *Service) orgCaller(ctx context.Context, orgID string) (string, error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return "", svcerr.Unauthenticated("user ID not found in context")
	}
	if orgID == "" {
		return "", svcerr.InvalidArgument("org_id is required")
	}
	if s.deps.OrgFeatures == nil {
		return "", svcerr.Unavailable("GTM's organization switch is not available on this server")
	}
	return userID, nil
}

// enablementPB is the org's switch with what the deployment says of it.
func (s *Service) enablementPB(orgID string, o orgfeatures.OptIn) *pb.GtmOrgEnablement {
	out := &pb.GtmOrgEnablement{
		OrgId:          orgID,
		SelfServe:      s.deps.Gtm.GetAllOrgs(),
		Enabled:        o.Enabled,
		UpdatedBy:      o.UpdatedBy,
		OnByDeployment: slices.Contains(featuregate.ParseOrgIDs(s.deps.Gtm.GetAllowedOrgIds()), orgID),
	}
	if !o.UpdatedAt.IsZero() {
		out.UpdatedAt = timestamppb.New(o.UpdatedAt)
	}
	return out
}
