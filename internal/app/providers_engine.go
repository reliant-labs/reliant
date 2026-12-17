// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"
	"log/slog"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/handlers/engine_run"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/workflowcatalog"
)

// Reliant Engine's providers (dev-docs/design/reliant-engine.md): the per-org
// switch every reliant.engine.v1 rpc asks.

// EngineGate is the featuregate.Gate of Reliant Engine: on for the orgs
// control-plane reports granted the "engine" entitlement
// (featuregate.NewEntitled), for their live members only. It is its own type
// so the deployment-time FeatureGate (GTM) and it are never confused.
type EngineGate struct{ featuregate.Gate }

// EngineGateDeps is where the grants and the membership are read.
type EngineGateDeps struct {
	// Authority is the token authority: control-plane's
	// AccessTokenInternalService on a hosted deployment, whose
	// ResolveEntitledOrgs lists the granted orgs.
	Authority tokenauthority.Authority
	// Membership is the org resolver authz decides org resources with; nil
	// when the deployment has no orgs.
	Membership *orgs.Resolver
	// Logger receives whether Engine can be on; nil is slog.Default().
	Logger *slog.Logger
}

// NewEngineGate builds the Engine gate. It fails closed: a deployment with no
// control plane, or no orgs, has a gate that allows nothing.
func NewEngineGate(d EngineGateDeps) (*EngineGate, error) {
	log := orDefaultLogger(d.Logger)
	src, hosted := d.Authority.(featuregate.EntitledOrgs)
	if !hosted || d.Membership == nil {
		log.Info("engine: off: this deployment has no control plane to grant it")
		return &EngineGate{featuregate.DenyAll()}, nil
	}
	return &EngineGate{featuregate.NewEntitled(src, d.Membership)}, nil
}

// Allowed is the Gate's answer for the acting principal. An end-user session
// token acts as its app's service account, and the question here is that
// account's membership of an org holding Engine, not access to a row, so the
// token's end-user binding (which authz refuses every org-membership decision
// under) is left out of it. What the session may reach is decided per row, by
// each handler, with the binding intact.
func (g *EngineGate) Allowed(ctx context.Context, f featuregate.Feature, userID, orgID string) (bool, error) {
	return g.Gate.Allowed(authz.WithoutEndUser(ctx), f, userID, orgID)
}

// RequireEngine refuses a request in an org that does not hold Reliant
// Engine (PermissionDenied, errreason.EngineNotEnabled), or for a caller who
// is no live member of it; nil when it does. It fails closed: no org, a
// deployment with none, and a grant that cannot be read are refusals. It is
// what the engine handlers other than engine_run ask (engine_end_user's and
// engine_approval's Deps.Gate), with the same answer engine_run's admit
// gives.
func (g *EngineGate) RequireEngine(ctx context.Context, orgID string) error {
	userID, _ := auth.GetUserIDFromContext(ctx)
	if g == nil || g.Gate == nil || orgID == "" || userID == "" {
		return engineNotEnabled()
	}
	ok, err := g.Allowed(ctx, featuregate.Engine, userID, orgID)
	if err != nil {
		return svcerr.WithCause(svcerr.Unavailable("could not verify Reliant Engine access; try again"), err)
	}
	if !ok {
		return engineNotEnabled()
	}
	return nil
}

func engineNotEnabled() error {
	return svcerr.WithReason(svcerr.PermissionDenied(
		"Reliant Engine is not enabled for this organization; it is available by request"),
		errreason.EngineNotEnabled)
}

// engineOrgs keeps a nil *orgs.Resolver a nil interface, so the engine
// handler reads "no orgs" and refuses, rather than calling a nil resolver.
func engineOrgs(r *orgs.Resolver) engine_run.OrgResolver {
	if r == nil {
		return nil
	}
	return r
}

// catalogOrgs is r as workflowcatalog's Orgs: nil (the interface) when r is,
// never a nil *orgs.Resolver, so a deployment with no orgs is refused by the
// catalog instead of panicking in it.
func catalogOrgs(r *orgs.Resolver) workflowcatalog.Orgs {
	if r == nil {
		return nil
	}
	return r
}
