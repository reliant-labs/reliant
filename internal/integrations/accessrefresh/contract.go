// Copyright (c) 2025 Reliant Labs

// Package accessrefresh keeps trigger owners' access snapshots fresh for an
// access-gated integration: which of the provider's resources each owner's OWN
// credential can see. Access-gated routing (internal/integrations/webhook)
// sends an event about a resource only to triggers whose owner holds a fresh
// grant for it, so this snapshot is what keeps one member of an account from
// receiving what only another member can see.
//
// The package is the provider-neutral half: who is due, the per-(user,
// integration) lease, what a success and each kind of failure do to the
// grants, recording the outcome, pruning, and the loop. A provider package
// (ghaccess) supplies a Source — reading the provider and classifying its
// errors — and builds one Refresher.
//
//forge:not-a-component: each provider's access package builds its own (ghaccess)
package accessrefresh

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// Source is one provider's side of a refresh.
type Source interface {
	// Read lists everything userID's own credentials can see now, and the
	// user's id at the provider. The grants become the user's whole set for
	// the integration, so a listing that cannot be completed is an error,
	// never a partial set; only access the user has definitely lost
	// contributes nothing.
	//
	// subjectID is one per user and is stamped on every grant: a provider
	// revocation can name it. "" is none.
	Read(ctx context.Context, userID string) (grants []core.IntegrationAccessGrant, subjectID string, err error)
	// IsPermanent reports whether a Read error means the user must act
	// (connect, reconnect) before any refresh can succeed: their grants are
	// then cleared. Any other error is transient and keeps them.
	IsPermanent(err error) bool
}

// Grants is where a user's access snapshot is kept.
// store.IntegrationEventAccessExtStore satisfies it.
type Grants interface {
	ReplaceIntegrationAccess(ctx context.Context, userID, integrationID, subjectID string, at time.Time, grants []core.IntegrationAccessGrant) error
	PruneIntegrationAccess(ctx context.Context, before time.Time) (int64, error)
}

// Refreshes is the lease and outcome of each user's refresh, and who has a
// trigger to refresh for. store.IntegrationAccessRefreshExtStore satisfies the
// first three; Owners is store.TriggerExtStore's sibling query, satisfied by
// store.IntegrationAccessRefreshExtStore too.
type Refreshes interface {
	ListIntegrationTriggerOwners(ctx context.Context, integration string) ([]string, error)
	ClaimIntegrationAccessRefresh(ctx context.Context, userID, integrationID string, now, leaseUntil, dueBefore time.Time) (bool, error)
	FinishIntegrationAccessRefresh(ctx context.Context, userID, integrationID string, at time.Time, ok bool, lastError string) error
}
