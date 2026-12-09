// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/logging"
)

// connectionEventRetentionInterval is how often the audit retention job runs.
const connectionEventRetentionInterval = 24 * time.Hour

// connectionEventPruner is the slice of the connection vault the job uses.
type connectionEventPruner interface {
	PruneConnectionEvents(ctx context.Context, before time.Time) (int64, error)
}

// ConnectionEventRetention deletes connection audit rows older than
// connections.EventRetention, once a day. Every replica runs it; the delete is
// idempotent, batched and skips nothing another replica needs.
type ConnectionEventRetention struct {
	vault connectionEventPruner
	now   func() time.Time
	// after is time.After; a test replaces it.
	after func(time.Duration) <-chan time.Time
}

// ConnectionEventRetentionDeps is the connection vault that is pruned.
type ConnectionEventRetentionDeps struct {
	ConnectionVault connectionvault.Service
}

// NewConnectionEventRetention is the retention loop.
//
//forge:root-only api
func NewConnectionEventRetention(d ConnectionEventRetentionDeps) (*ConnectionEventRetention, error) {
	return &ConnectionEventRetention{vault: d.ConnectionVault, now: time.Now, after: time.After}, nil
}

// Run prunes at start and then daily, until ctx ends.
func (r *ConnectionEventRetention) Run(ctx context.Context) error {
	for {
		r.pass(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-r.after(connectionEventRetentionInterval):
		}
	}
}

// pass is one prune. A failure is logged and retried by the next pass.
func (r *ConnectionEventRetention) pass(ctx context.Context) {
	cutoff := r.now().Add(-connections.EventRetention)
	n, err := r.vault.PruneConnectionEvents(ctx, cutoff)
	switch {
	case err != nil && ctx.Err() == nil:
		logging.WarnContext(ctx, "connection audit retention: pruning failed", "deleted", n, "cutoff", cutoff, "error", err)
	case n > 0:
		logging.InfoContext(ctx, "connection audit retention: pruned events", "deleted", n, "cutoff", cutoff)
	}
}
