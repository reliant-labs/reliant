package work

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// GetWorkAccess reports whether work is enabled for the org, and, when it is,
// what a client needs to use it: the org, the caller and the web app's origin.
// A refusal carries none of them, so it reads the same for a non-member, an
// org that does not exist and an org without the feature.
func (s *Service) GetWorkAccess(
	ctx context.Context,
	req *connect.Request[pb.GetWorkAccessRequest],
) (*connect.Response[pb.GetWorkAccessResponse], error) {
	actor, err := actorIn(ctx, req.Msg.GetOrgId())
	if err != nil {
		return nil, err
	}
	if actor.OrgID == "" {
		if actor.OrgID, err = actingOrg(ctx, actor.UserID); err != nil {
			return nil, err
		}
	}
	enabled, err := s.deps.Domain.GetAccess(ctx, actor)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	out := &pb.GetWorkAccessResponse{Enabled: enabled}
	if enabled {
		out.OrgId, out.UserId = actor.OrgID, actor.UserID
		out.AppUrl = strings.TrimRight(strings.TrimSpace(s.deps.Notifications.GetAppUrl()), "/")
	}
	return connect.NewResponse(out), nil
}

// actingOrg is the org a request naming none is about: the one its credential
// is bound to, else the caller's default, else none. It names a candidate,
// never a grant: the domain still checks the caller's membership of it. A
// default that cannot be read is Unavailable, never a guess.
func actingOrg(ctx context.Context, userID string) (string, error) {
	if org, bound := authz.CredentialOrg(ctx); bound {
		return org, nil
	}
	org, err := authz.DefaultOrg(ctx, userID)
	switch {
	case errors.Is(err, authz.ErrDenied):
		return "", nil
	case err != nil:
		return "", svcerr.Wrap(orgs.LookupFailed(ctx, "could not resolve your organization; try again", err))
	}
	return org, nil
}
