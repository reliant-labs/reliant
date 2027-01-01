// Copyright (c) 2026 Reliant Labs

package app

import (
	"log/slog"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/tokenauthority"
	"github.com/reliant-labs/reliant/internal/work"
)

// Tasks and goals (dev-docs/design/work.md): the domain reliant.v1.WorkService
// serves.

// WorkDomain is the api-server's tasks-and-goals domain.
type WorkDomain struct{ work.Service }

// WorkDomainDeps is the database, and where the `work` grants and the
// membership its gate asks are read.
type WorkDomainDeps struct {
	DB orm.Context
	// Authority is the token authority: control-plane's
	// AccessTokenInternalService on a hosted deployment, whose
	// ResolveEntitledOrgs lists the orgs granted `work`.
	Authority tokenauthority.Authority
	// Membership is the org resolver authz decides org resources with; nil
	// when the deployment has no orgs.
	Membership *orgs.Resolver
	// Logger is slog.Default() when nil.
	Logger *slog.Logger
}

// NewWorkDomain builds the domain behind its gate. It fails closed: a
// deployment with no control plane, or no orgs, allows nothing.
//
//forge:root-only api,worker
func NewWorkDomain(d WorkDomainDeps) (*WorkDomain, error) {
	log := orDefaultLogger(d.Logger)
	gate := featuregate.DenyAll()
	var membership featuregate.Membership
	src, hosted := d.Authority.(featuregate.EntitledOrgs)
	if hosted && d.Membership != nil {
		membership = d.Membership
		gate = featuregate.NewEntitled(src, membership)
	} else {
		log.Info("work: off: this deployment has no control plane to grant it")
	}
	svc, err := work.NewInstrumented(work.Deps{DB: d.DB, Gate: gate, Membership: membership, Logger: log})
	if err != nil {
		return nil, err
	}
	return &WorkDomain{svc}, nil
}
