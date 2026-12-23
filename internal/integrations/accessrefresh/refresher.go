// Copyright (c) 2025 Reliant Labs
package accessrefresh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/orm"
)

// The timings are shared by every integration: they are set against
// core.IntegrationAccessFreshness, which routing applies to all of them, and
// pruning is not scoped to one integration.
const (
	// RefreshInterval is how often a trigger owner's access is re-read. It
	// sits well inside webhook.AccessFreshness (an hour), so a healthy
	// snapshot never ages out, and three failed refreshes in a row still
	// leave time to recover before routing stops.
	RefreshInterval = 10 * time.Minute
	// pruneAfter drops grants nobody has refreshed in a day: routing stopped
	// trusting them long before.
	pruneAfter = 24 * time.Hour
	// leaseFor bounds one replica's claim on refreshing one user.
	leaseFor = 2 * time.Minute
	// maxLastError bounds the error text kept on a refresh row.
	maxLastError = 500
)

// Config is one integration's Refresher.
type Config struct {
	// IntegrationID keys the grants, the refresh leases and the trigger
	// owners ("github").
	IntegrationID string
	// Label is the provider's name in log messages ("GitHub").
	Label string
	// Package is the provider package's name ("ghaccess"): it names the
	// pass's span and prefixes errors.
	Package string

	Source    Source
	Grants    Grants
	Refreshes Refreshes

	// Logger nil discards.
	Logger *slog.Logger
	// Now nil is time.Now.
	Now func() time.Time
}

// Refresher re-reads users' access to one integration.
type Refresher struct {
	cfg Config
}

// New builds a Refresher.
func New(cfg Config) *Refresher {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Refresher{cfg: cfg}
}

// Refresh re-reads userID's access and replaces their grants with it.
//
// A permanent failure (see Source.IsPermanent) clears the grants: access that
// can no longer be confirmed is not kept. A transient failure writes nothing,
// so the last snapshot stands until it ages out of webhook.AccessFreshness.
func (r *Refresher) Refresh(ctx context.Context, userID string) error {
	at := r.cfg.Now().UTC()
	grants, subject, err := r.cfg.Source.Read(ctx, userID)
	if err != nil {
		if r.cfg.Source.IsPermanent(err) {
			if clearErr := r.cfg.Grants.ReplaceIntegrationAccess(ctx, userID, r.cfg.IntegrationID, "", at, nil); clearErr != nil {
				return errors.Join(err, fmt.Errorf("clear access: %w", clearErr))
			}
		}
		return err
	}
	// Only the successful provider snapshot commits independently of activation.
	// Token renewal and failure cleanup must join their caller's transaction.
	// Snapshot rows are not read by activation and remain valid on rollback;
	// joining their writes would make concurrent activations conflict.
	ctx = orm.Detached(ctx)
	if err := r.cfg.Grants.ReplaceIntegrationAccess(ctx, userID, r.cfg.IntegrationID, subject, at, grants); err != nil {
		return fmt.Errorf("%s: record access: %w", r.cfg.Package, err)
	}
	return nil
}

// RefreshDue refreshes every user with an enabled trigger of the integration
// whose refresh is due and whose lease this replica wins, then prunes grants
// nobody has refreshed in a day.
func (r *Refresher) RefreshDue(ctx context.Context) {
	owners, err := r.cfg.Refreshes.ListIntegrationTriggerOwners(ctx, r.cfg.IntegrationID)
	if err != nil {
		r.cfg.Logger.WarnContext(ctx, "listing "+r.cfg.Label+" trigger owners failed", "error", err)
		return
	}
	for _, userID := range owners {
		if ctx.Err() != nil {
			return
		}
		now := r.cfg.Now().UTC()
		ok, err := r.cfg.Refreshes.ClaimIntegrationAccessRefresh(ctx, userID, r.cfg.IntegrationID, now, now.Add(leaseFor), now.Add(-RefreshInterval))
		if err != nil {
			r.cfg.Logger.WarnContext(ctx, "claiming a "+r.cfg.Label+" access refresh failed", "user_id", userID, "error", err)
			continue
		}
		if !ok {
			continue
		}
		refreshErr := r.Refresh(ctx, userID)
		if refreshErr != nil {
			r.cfg.Logger.WarnContext(ctx, r.cfg.Label+" access refresh failed", "user_id", userID, "permanent", r.cfg.Source.IsPermanent(refreshErr), "error", refreshErr)
		}
		if err := r.finish(ctx, userID, refreshErr); err != nil {
			r.cfg.Logger.WarnContext(ctx, "recording a "+r.cfg.Label+" access refresh failed", "user_id", userID, "error", err)
		}
	}
	if _, err := r.cfg.Grants.PruneIntegrationAccess(ctx, r.cfg.Now().Add(-pruneAfter)); err != nil {
		r.cfg.Logger.WarnContext(ctx, "pruning stale "+r.cfg.Label+" access failed", "error", err)
	}
}

// finish releases the lease and records the outcome: refreshed_at moves only
// on success, and the stored error is cut to maxLastError bytes.
func (r *Refresher) finish(ctx context.Context, userID string, refreshErr error) error {
	lastError := ""
	if refreshErr != nil {
		lastError = refreshErr.Error()
		if len(lastError) > maxLastError {
			lastError = lastError[:maxLastError]
		}
	}
	return r.cfg.Refreshes.FinishIntegrationAccessRefresh(context.WithoutCancel(ctx), userID, r.cfg.IntegrationID, r.cfg.Now().UTC(), refreshErr == nil, lastError)
}

// Run refreshes due users every minute until ctx is done. Every api-server
// replica may run it: leases keep two from refreshing one user at once.
func (r *Refresher) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		// One trace per pass, so its queries and provider calls nest under it.
		_ = observe.RunRoot(ctx, r.cfg.Package+".refresh_due", func(ctx context.Context) error {
			r.RefreshDue(ctx)
			return nil
		})
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
