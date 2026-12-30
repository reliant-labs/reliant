// Copyright (c) 2025 Reliant Labs

// Package automationcred holds the delegated credential an unattended trigger
// fire uses to wake the ONE daemon its trigger names.
//
// The token is a daemon-bound `daemon:resume` rlat_ minted while the user is
// signed in, stored in api_keys under a reserved per-daemon provider name. It
// is read only through BearerFor, only for an exact daemon id.
//
// Built by hand, by internal/app's NewWorkerDaemonRouter provider
// (providers_worker.go): never a node compose.go constructs from Deps.
//
//forge:provided
package automationcred

import "context"

// Service picks the Bearer for a control-plane call.
type Service interface {
	// BearerFor returns the user's live session, else the stored automation
	// token for exactly daemonID (only when daemonID != "" and ctx is
	// Allow-marked), else "". A run held to its own session
	// (auth.WithRunSession) gets them the other way round: the token made for
	// it first, then the session it was given, if any.
	BearerFor(ctx context.Context, userID, daemonID string) (string, error)
}

// KeyStore reads the stored automation tokens. automationtokens.Service
// satisfies it.
type KeyStore interface {
	GetAutomationToken(ctx context.Context, userID, daemonID string) (string, error)
}

// Deps are the resolver's collaborators.
type Deps struct {
	// Keys holds each daemon's stored automation token. nil serves only the
	// user's live session.
	Keys KeyStore
}
