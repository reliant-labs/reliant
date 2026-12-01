package engineusage

import (
	"context"
	"errors"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/orgs"
)

// ReasonMissingScope is the reason of a member refused because they do not
// hold the org grant (billing:read) a usage read needs.
const ReasonMissingScope = "missing_scope"

// ReasonNoOrg is the reason of a caller who acts in no organization: a
// machine credential bound to none, or a person who belongs to none. Engine
// usage is always an organization's.
const ReasonNoOrg = "engine_usage_no_org"

// Authorize resolves the org a usage read reads, ALWAYS from the caller and
// never from the request, and admits the caller to it:
//
//   - a machine credential (an rlat_ access token) reads the one org it is
//     bound to, and must carry billing:read among its own scopes;
//   - a service account's key (an Engine app, auth.IsServiceAccount) is
//     admitted by that key scope alone: it has no org grants to ask;
//   - a person signed in to the app reads their default org (orgs.Resolver
//     DefaultOrg); any other software credential (the CLI login, an OAuth
//     client) is refused;
//   - a person and any other machine credential must then be a live member
//     of that org holding billing:read there, asked of control-plane now
//     (authz.RequireOrgScope), so a revoked grant stops the next read.
//
// The errors are svcerr values with typed reasons; an outage is Unavailable
// (fail closed). GetUsage and ExportUsage call it themselves, so a handler
// need not; it is exported for a handler that must decide before it starts
// streaming.
func Authorize(ctx context.Context, callerOrgs CallerOrgs) (orgID string, err error) {
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok || userID == "" {
		return "", svcerr.Unauthenticated("user ID not found in context")
	}
	if p, isMachine := auth.MachineTokenFromContext(ctx); isMachine {
		if err := p.Require(fat.ScopeBillingRead); err != nil {
			return "", err
		}
		if p.OrgID == "" {
			return "", svcerr.WithReason(svcerr.PermissionDenied(
				"this credential is not bound to an organization; Engine usage is an organization's"), ReasonNoOrg)
		}
		if auth.IsServiceAccount(ctx) {
			// An app's key: billing:read on the key is the whole grant (owner
			// decision 2026-12-01). A service account holds no
			// org_member_grants row; it is a member of exactly the one org
			// its key is bound to, and control-plane's introspection already
			// refuses a key whose account is deleted or whose org lost the
			// service_accounts entitlement. What else billing:read could
			// reach is closed by the interceptor's service-account
			// allowlist, which names only GetUsage and ExportUsage.
			return p.OrgID, nil
		}
		orgID = p.OrgID
	} else {
		if err := auth.RequirePerson(ctx, "read the organization's Engine usage"); err != nil {
			return "", err
		}
		if callerOrgs == nil {
			return "", svcerr.WithReason(svcerr.FailedPrecondition("this deployment has no organizations"), ReasonNoOrg)
		}
		def, err := callerOrgs.DefaultOrg(ctx, userID)
		if err != nil {
			return "", svcerr.WithCause(svcerr.Unavailable("your organization could not be resolved; try again"), err)
		}
		if def == "" {
			return "", svcerr.WithReason(svcerr.FailedPrecondition("you do not belong to an organization"), ReasonNoOrg)
		}
		orgID = def
	}
	err = authz.RequireOrgScope(ctx, userID, orgID, string(fat.ScopeBillingRead))
	switch {
	case err == nil:
		return orgID, nil
	case errors.Is(err, authz.ErrMissingOrgScope):
		return "", svcerr.WithReason(svcerr.PermissionDenied(
			"Reading the organization's Engine usage needs the billing:read permission in it. Ask an owner of the organization to grant it."),
			ReasonMissingScope)
	case errors.Is(err, authz.ErrMembershipUnavailable):
		return "", svcerr.WithCause(svcerr.Unavailable("the organization's membership could not be checked; try again"), err)
	default:
		// A credential whose user left the org: nothing about it is told.
		return "", svcerr.WithReason(svcerr.PermissionDenied("you are not a member of this organization"), orgs.ReasonNotOrgMember)
	}
}
