// Copyright (c) 2025 Reliant Labs

package app

import (
	"context"
	"time"

	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/dblock"
	"github.com/reliant-labs/reliant/internal/logging"
)

// connectionEventRetentionInterval is how often the audit retention job runs.
const connectionEventRetentionInterval = 24 * time.Hour

// connectionEventPruner is the slice of the connection vault the job uses.
type connectionEventPruner interface {
	PruneConnectionEvents(ctx context.Context, before time.Time) (int64, error)
	EraseDeletedUsersConnectionEvents(ctx context.Context) (int64, error)
}

// ConnectionEventRetention deletes connection audit rows older than
// connections.EventRetention, once a day, and takes deleted accounts out of the
// rest: what an account's deletion did not finish itself, and uses recorded
// while it committed. Every replica runs the loop, and
// each pass is taken by one replica at a time (an advisory lock): a pass that
// finds the lock held does nothing. The delete is batched and capped per pass,
// so a long history is worked off over several nights.
type ConnectionEventRetention struct {
	vault  connectionEventPruner
	locker dblock.Service
	now    func() time.Time
	// after is time.After; a test replaces it.
	after func(time.Duration) <-chan time.Time
}

// ConnectionEventRetentionDeps is the connection vault that is pruned, and
// the lock a pass runs under.
type ConnectionEventRetentionDeps struct {
	ConnectionVault connectionvault.Service
	Locks           dblock.Service
}

// NewConnectionEventRetention is the retention loop.
//
//forge:root-only api
func NewConnectionEventRetention(d ConnectionEventRetentionDeps) (*ConnectionEventRetention, error) {
	return &ConnectionEventRetention{vault: d.ConnectionVault, locker: d.Locks, now: time.Now, after: time.After}, nil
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

// pass is one erasure and one prune. A failure of either is logged and retried
// by the next pass, and does not stop the other.
func (r *ConnectionEventRetention) pass(ctx context.Context) {
	if r.locker != nil {
		release, ok, err := r.locker.TryLock(ctx, dblock.ConnectionEventRetention)
		if err != nil {
			logging.WarnContext(ctx, "connection audit retention: taking the lock failed", "error", err)
			return
		}
		if !ok {
			return
		}
		defer release()
	}
	n, err := r.vault.EraseDeletedUsersConnectionEvents(ctx)
	switch {
	case err != nil && ctx.Err() == nil:
		logging.WarnContext(ctx, "connection audit retention: erasing deleted accounts failed", "changed", n, "error", err)
	case n > 0:
		logging.InfoContext(ctx, "connection audit retention: erased deleted accounts", "changed", n)
	}
	cutoff := r.now().Add(-connections.EventRetention)
	n, err = r.vault.PruneConnectionEvents(ctx, cutoff)
	switch {
	case err != nil && ctx.Err() == nil:
		logging.WarnContext(ctx, "connection audit retention: pruning failed", "deleted", n, "cutoff", cutoff, "error", err)
	case n > 0:
		logging.InfoContext(ctx, "connection audit retention: pruned events", "deleted", n, "cutoff", cutoff)
	}
}
