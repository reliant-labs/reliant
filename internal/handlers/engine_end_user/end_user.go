package engine_end_user

import (
	"context"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// ReasonAppKeyRequired is the refusal reason of every EngineEndUserService
// rpc to a caller that is not an app key: a person's session or access token,
// and an end-user session token.
const ReasonAppKeyRequired = "app_key_required"

// appKey is the caller as an app key, the only caller this service has: an
// access token acting as a service account (auth.IsServiceAccount) with no
// end-user binding. Its org is the org every rpc acts in. Every other caller
// is PermissionDenied (app_key_required), and so is an org without Reliant
// Engine (Deps.Gate).
func (s *Service) appKey(ctx context.Context) (*fat.Principal, error) {
	p, ok := auth.MachineTokenFromContext(ctx)
	_, endUser := auth.EndUserID(ctx)
	if !ok || !auth.IsServiceAccount(ctx) || endUser || p.OrgID == "" || p.TokenID == "" {
		return nil, svcerr.WithReason(svcerr.PermissionDenied(
			"only an app key (a service account's key) can manage end users"), ReasonAppKeyRequired)
	}
	if s.deps.Gate == nil {
		return nil, svcerr.PermissionDenied("Reliant Engine entitlement is not configured")
	}
	if err := s.deps.Gate.RequireEngine(ctx, p.OrgID); err != nil {
		return nil, err
	}
	return p, nil
}

// endUserRef is a request's end user: by id, or by the customer's id.
type endUserRef interface {
	GetEndUserId() string
	GetExternalId() string
}

// lookup is orgID's end user ref names: NotFound for none, or one of another
// org; InvalidArgument when ref names neither.
func (s *Service) lookup(ctx context.Context, orgID string, ref endUserRef) (*core.EndUser, error) {
	switch {
	case ref.GetEndUserId() != "":
		return s.deps.EndUsers.Get(ctx, orgID, ref.GetEndUserId())
	case ref.GetExternalId() != "":
		return s.deps.EndUsers.GetByExternalID(ctx, orgID, ref.GetExternalId())
	}
	return nil, svcerr.InvalidArgument("end_user_id or external_id is required")
}

func endUserToProto(u *core.EndUser) *pb.EndUser {
	if u == nil {
		return nil
	}
	return &pb.EndUser{
		Id:          u.ID,
		ExternalId:  u.ExternalID,
		DisplayName: u.DisplayName,
		Metadata:    u.Metadata,
		CreatedAt:   timestamppb.New(u.CreatedAt),
		UpdatedAt:   timestamppb.New(u.UpdatedAt),
	}
}
