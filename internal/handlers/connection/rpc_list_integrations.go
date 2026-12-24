package connection

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/connectionrpc"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/logging"
)

func (s *Service) ListIntegrations(ctx context.Context, req *connect.Request[reliantv1.ListIntegrationsRequest]) (*connect.Response[reliantv1.ListIntegrationsResponse], error) {
	userID, err := connectionrpc.Caller(ctx)
	if err != nil {
		return nil, err
	}
	integrations := s.entitledIntegrations(ctx, userID, req.Msg.GetOrgId(), s.deps.Connections.ListIntegrations())
	// The org's policy only when the request names the org: an old client,
	// which never does, sees the catalog as before.
	var policies map[string]connections.IntegrationPolicy
	if org := req.Msg.GetOrgId(); org != "" {
		ids := make([]string, 0, len(integrations))
		for _, i := range integrations {
			ids = append(ids, i.ID)
		}
		if policies, err = s.deps.Connections.OrgIntegrationPolicies(ctx, userID, org, ids); err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("connection service error"))
		}
	}
	out := []*reliantv1.Integration{}
	for _, i := range integrations {
		in := &reliantv1.Integration{Id: i.ID, DisplayName: i.DisplayName, ConnectsThrough: i.ConnectsThrough, RequiredScopes: i.RequiredScopes, RequiresAllowedHosts: i.RequiresAllowedHosts}
		for _, m := range i.Methods {
			in.Methods = append(in.Methods, &reliantv1.IntegrationAuthMethod{
				Kind: connectionrpc.AuthKind(m.Kind), Available: m.Available,
				UnavailableReason: m.Reason, FieldLabels: m.FieldLabels, ReliantMints: m.ReliantMints,
			})
		}
		for _, p := range i.Params {
			in.ConnectionParams = append(in.ConnectionParams, &reliantv1.IntegrationConnectionParam{
				Name: p.GetName(), DisplayName: p.GetDisplayName(), Description: p.GetDescription(),
				Pattern: p.GetPattern(), DefaultValue: p.GetDefaultValue(), Required: p.GetDefaultValue() == "",
			})
		}
		if pol, ok := policies[i.ID]; ok {
			in.OrgPolicy = &reliantv1.IntegrationOrgPolicy{Allowed: pol.Allowed, Enforced: pol.Enforced, PolicyVersion: pol.Version}
		}
		out = append(out, in)
	}
	return connect.NewResponse(&reliantv1.ListIntegrationsResponse{Integrations: out}), nil
}

// entitledIntegrations is integrations less those gated behind a feature
// (IntegrationManifest.feature) the caller is not entitled to: in orgID when
// the request names one, else in any org of theirs. To anyone else such an
// integration does not exist. It fails closed: no gate, a refusal or an error
// hides it.
func (s *Service) entitledIntegrations(ctx context.Context, userID, orgID string, integrations []connections.Integration) []connections.Integration {
	answers := map[string]bool{}
	entitled := func(feature string) bool {
		if allowed, asked := answers[feature]; asked {
			return allowed
		}
		allowed := false
		if s.deps.Gate != nil {
			var err error
			if orgID != "" {
				allowed, err = s.deps.Gate.Allowed(ctx, featuregate.Feature(feature), userID, orgID)
			} else {
				allowed, err = s.deps.Gate.AllowedForUser(ctx, featuregate.Feature(feature), userID)
			}
			if err != nil {
				logging.WarnContext(ctx, "[connection] Could not establish whether the caller is entitled to a feature; leaving its integrations out",
					"feature", feature, "error", err)
				allowed = false
			}
		}
		answers[feature] = allowed
		return allowed
	}
	out := integrations[:0:0]
	for _, in := range integrations {
		if in.Feature == "" || entitled(in.Feature) {
			out = append(out, in)
		}
	}
	return out
}
