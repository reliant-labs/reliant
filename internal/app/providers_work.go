// Copyright (c) 2026 Reliant Labs

package app

import (
	"log/slog"

	"github.com/reliant-labs/forge/pkg/orm"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/work"
)

// Tasks and goals (dev-docs/design/work.md): the domain reliant.v1.WorkService
// serves.

// WorkDomain is the api-server's tasks-and-goals domain.
type WorkDomain struct{ work.Service }

// WorkDomainDeps is the database, and what workGate decides from.
type WorkDomainDeps struct {
	DB orm.Context
	// Work is ServerProcessConfig.work (RELIANT_WORK_ALL_ORGS).
	Work *configv1.WorkConfig
	// Authority is the token authority: control-plane's
	// AccessTokenInternalService on a hosted deployment, whose
	// ResolveEntitledOrgs lists the orgs granted `work`. Asked only with
	// all_orgs off.
	Authority tokenauthority.Authority
	// Membership is the org resolver authz decides org resources with; nil
	// when the deployment has no orgs.
	Membership *orgs.Resolver
	// Logger is slog.Default() when nil.
	Logger *slog.Logger
}

// workGate is who has tasks and goals: the one decision behind nav and the
// WorkService rpcs (NewWorkDomain) and the agent's work tools (NewFeatureGate).
// Every org has them, for its live members; with cfg.all_orgs off, only the
// orgs control-plane granted `work`. A nil cfg is off. It fails closed: no
// orgs (no control plane) allows nobody.
func workGate(cfg *configv1.WorkConfig, authority tokenauthority.Authority, membership *orgs.Resolver) featuregate.Gate {
	// A nil *orgs.Resolver must not become a non-nil Membership.
	if membership == nil {
		return featuregate.DenyAll()
	}
	if cfg.GetAllOrgs() {
		return featuregate.NewMembers(membership, membership)
	}
	// NewEntitled denies all when the authority lists no entitlements.
	src, _ := authority.(featuregate.EntitledOrgs)
	return featuregate.NewEntitled(src, membership)
}

// NewWorkDomain builds the domain behind workGate.
//
//forge:root-only api,worker
func NewWorkDomain(d WorkDomainDeps) (*WorkDomain, error) {
	log := orDefaultLogger(d.Logger)
	var membership featuregate.Membership
	if d.Membership != nil {
		membership = d.Membership
	}
	switch {
	case membership == nil:
		log.Info("work: off: this deployment has no organizations (no control plane)")
	case d.Work.GetAllOrgs():
		log.Info("work: on for every organization")
	default:
		log.Info("work: on only for organizations granted `work` (RELIANT_WORK_ALL_ORGS is off)")
	}
	svc, err := work.NewInstrumented(work.Deps{DB: d.DB, Gate: workGate(d.Work, d.Authority, d.Membership), Membership: membership, Logger: log})
	if err != nil {
		return nil, err
	}
	return &WorkDomain{svc}, nil
}
