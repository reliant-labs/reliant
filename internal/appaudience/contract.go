// Copyright (c) 2026 Reliant Labs

// Package appaudience tells the control plane who can open the project each
// hosted app belongs to (AppAccessInternalService.SetAppAudience). The control
// plane keeps a copy per app and decides access to the app from it; reliant is
// the system of record.
//
// The changes go through an outbox (store app_audience_outbox): database
// triggers mark an app due in the transaction of every change of its project,
// the project's members or the app's link, so the sharing rpcs never wait for
// a send and no writer is forgotten. The worker (Converge) sends the app's
// full current state, ordered by the row's version, until the control plane
// answers. Nothing is dropped: a control plane that is down, or one that
// predates the service, is retried. Every app is also marked again once a day.
//
// Until a change is sent the control plane decides from the old copy, so the
// worker logs what is unsent (ReportBacklog) for an alert to read.
package appaudience

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/controlplane"
)

// BacklogMessage is the line ReportBacklog logs. The control plane's
// AppAudienceUnsent alert matches it: do not reword it.
const BacklogMessage = "app audience: unsent changes"

// ControlPlane is the control plane's half (controlplane.Service is one).
type ControlPlane interface {
	SetAppAudience(ctx context.Context, statement controlplane.AppAudienceStatement) (controlplane.AppAudienceOutcome, error)
}

// Pass is what one Converge pass did.
type Pass struct {
	// Attempted apps, and how many of them the control plane answered for.
	Attempted, Sent int
	// Remarked apps: marked again by the daily re-send.
	Remarked int64
}

// Service keeps the control plane's copies in step.
type Service interface {
	// Converge is one pass of the worker: it marks a few apps not marked for a
	// day again, then sends up to limit due apps, ending early when the
	// control plane as a whole does not answer.
	Converge(ctx context.Context, limit int) (Pass, error)
	// ReportBacklog logs how many apps are unsent and the age of the oldest.
	// An alert reads the line, and its absence.
	ReportBacklog(ctx context.Context) error
}

// Deps are the service's collaborators.
type Deps struct {
	DB orm.Context
	// ControlPlane is nil without a hosted control plane, or without an
	// internal-service identity to sign as: nothing is sent or reported.
	// forge:optional-dep
	ControlPlane ControlPlane
}

// New builds the service over deps.
func New(deps Deps) Service {
	return &service{db: deps.DB, cp: deps.ControlPlane}
}
