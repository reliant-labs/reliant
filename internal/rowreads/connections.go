// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A user's connections as metadata (never their ciphertext:
// internal/credentials/connectionvault holds that), and the access snapshot
// app-level provider events are routed by. The trigger, webhook, connection
// and GTM areas all name these in their store roles, so they ride with the
// by-id reads. The access model is in the migration
// 20261005061008_integration_event_access.sql: an event about a resource (a
// GitHub repository) reaches a trigger only when its owner's own provider
// credential recently reported that resource as visible.

// GetConnection returns the user's own live connection: its metadata only.
// The trigger paths resolve an activation's owner through it.
func (r Reads) GetConnection(ctx context.Context, userID, id string) (*core.Connection, error) {
	if r.db == nil {
		return nil, ErrNoDatabase
	}
	return store.GetUserConnection(ctx, r.db, userID, id)
}

// DefaultConnection returns the user's default live connection to an
// integration: metadata only.
func (r Reads) DefaultConnection(ctx context.Context, userID, integrationID string) (*core.Connection, error) {
	if r.db == nil {
		return nil, ErrNoDatabase
	}
	return store.DefaultUserConnection(ctx, r.db, userID, integrationID)
}

// ConnectionsVersion identifies the state of the user's live connections to an
// integration (store.UserConnectionsVersion).
func (r Reads) ConnectionsVersion(ctx context.Context, userID, integrationID string) (string, error) {
	if r.db == nil {
		return "", ErrNoDatabase
	}
	return store.UserConnectionsVersion(ctx, r.db, userID, integrationID)
}

// GetIntegrationAccessSubject is the user's id at the provider as the access
// refresher last recorded it, or "" when nothing refreshed at or after
// freshAfter records one.
func (r Reads) GetIntegrationAccessSubject(ctx context.Context, userID, integrationID string, freshAfter time.Time) (string, error) {
	if r.db == nil {
		return "", ErrNoDatabase
	}
	return store.GetIntegrationAccessSubject(ctx, r.db, userID, integrationID, freshAfter)
}

// RevokeIntegrationAccess deletes the grants a provider revocation names, for
// every user. It returns how many it removed.
func (r Reads) RevokeIntegrationAccess(ctx context.Context, integrationID string, rev core.IntegrationAccessRevocation) (int64, error) {
	if r.db == nil {
		return 0, ErrNoDatabase
	}
	n, err := store.RevokeIntegrationAccess(ctx, r.db, integrationID, rev)
	if err != nil {
		return 0, fmt.Errorf("revoke integration access: %w", err)
	}
	return n, nil
}

// ListToolGrants returns every grant a tool result in chatID recorded, one
// entry per result, ordered by thread. A load_tool result records its grants
// in the same write as its content (tool_call_results.granted_tools), so this
// is the durable record of what each thread was granted — the one a coarse
// fresh restart rebuilds the threads' grants from after the execution that
// held them in memory died.
func (r Reads) ListToolGrants(ctx context.Context, chatID string) ([]*core.ToolGrant, error) {
	if r.db == nil {
		return nil, ErrNoDatabase
	}
	if chatID == "" {
		return nil, fmt.Errorf("chat ID cannot be empty")
	}
	return store.ListToolGrants(ctx, r.db, chatID)
}
