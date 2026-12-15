package engine_end_user

import (
	"context"
	"fmt"
	"slices"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/reliant-labs/reliant/gen/reliant/engine/v1"
	"github.com/reliant-labs/reliant/internal/accesstokenclient"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
)

// CreateSessionToken exchanges the app key for an end-user session token
// bound to one end user of its org (engine design §4.2, D3). The end user is
// resolved here, in the key's org (NotFound otherwise), because the token
// authority stores the binding as an opaque id it cannot check. The
// authority enforces the rest: the key is a live, unbound service-account key
// of that org, runs:read only when the key holds it, and the token lives only
// while the key does.
func (s *Service) CreateSessionToken(
	ctx context.Context,
	req *connect.Request[pb.CreateSessionTokenRequest],
) (*connect.Response[pb.CreateSessionTokenResponse], error) {
	key, err := s.appKey(ctx)
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	scopes, err := sessionScopes(req.Msg.GetScopes())
	if err != nil {
		return nil, svcerr.Wrap(err)
	}
	var ttl = accesstokenclient.MaxEndUserSessionTTL
	if d := req.Msg.GetTtl(); d != nil {
		if err := d.CheckValid(); err != nil {
			return nil, svcerr.InvalidArgument("ttl is not a duration")
		}
		ttl = d.AsDuration()
		if ttl < accesstokenclient.MinEndUserSessionTTL || ttl > accesstokenclient.MaxEndUserSessionTTL {
			return nil, svcerr.InvalidArgument("ttl must be between 1s and 1h")
		}
	}
	eu, err := s.lookup(ctx, key.OrgID, req.Msg)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to mint the session token"))
	}
	var session tokenauthority.EndUserSession
	err = s.deps.Lifecycle.WithEngineEndUserLifecycle(ctx, key.OrgID, eu.ID, func(ctx context.Context) error {
		var err error
		session, err = s.deps.Tokens.ExchangeEndUserSessionToken(ctx, tokenauthority.EndUserSessionRequest{
			SubjectTokenID: key.TokenID,
			OrgID:          key.OrgID,
			EndUserID:      eu.ID,
			Scopes:         scopes,
			TTL:            ttl,
		})
		return err
	})
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Unavailable("could not mint the session token"))
	}
	return connect.NewResponse(&pb.CreateSessionTokenResponse{
		Token:     session.Plaintext,
		ExpiresAt: timestamppb.New(session.ExpiresAt),
		Scopes:    session.Scopes,
		EndUserId: session.EndUserID,
		TokenId:   session.TokenID,
	}), nil
}

// sessionScopes is the request's scopes as end-user session scopes: a
// non-empty, duplicate-free subset of accesstokenclient.EndUserSessionScopes,
// else InvalidArgument.
func sessionScopes(names []string) ([]fat.Scope, error) {
	if len(names) == 0 {
		return nil, svcerr.InvalidArgument("scopes must name at least one end-user session scope")
	}
	out := make([]fat.Scope, 0, len(names))
	for _, n := range names {
		s := fat.Scope(n)
		if !slices.Contains(accesstokenclient.EndUserSessionScopes, s) {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("%q is not an end-user session scope (runs:read, approvals:decide, questions:answer)", n))
		}
		if slices.Contains(out, s) {
			return nil, svcerr.InvalidArgument(fmt.Sprintf("scope %q is named twice", n))
		}
		out = append(out, s)
	}
	return out, nil
}
