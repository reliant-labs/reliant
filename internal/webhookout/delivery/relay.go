// Copyright (c) 2025 Reliant Labs
package delivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

// Relay fans run events out of webhook_outbox: for each row it records a
// delivery to every enabled endpoint of the event's org whose filter admits
// it, starts each delivery's workflow, and then deletes the row.
//
// Why an outbox the projection writes, and not a cursor per endpoint over
// run_event_log: the log's seq orders one run, not the org, and nothing else
// in it is commit-ordered across runs (a global sequence is allocated before
// commit, so a cursor over it skips a row that commits after a higher one).
// The outbox row is inserted by the same statement as its log row
// (store.ProjectRunEvent), so it exists exactly when the event does, and the
// relay can never miss one. dev-docs/design/webhooks-out.md has the argument.
//
// Several relays (one per worker) share the queue: rows are leased with SKIP
// LOCKED, and a row whose relay died mid-fan-out is leased again once its lease
// expires. A second fan-out of a row is harmless: its deliveries are recorded
// ON CONFLICT DO NOTHING and their workflow ids are deterministic
// (core.WebhookDeliveryID) and started with REJECT_DUPLICATE, so no event is
// ever delivered twice by the fan-out.
type Relay struct {
	outbox     Outbox
	endpoints  Endpoints
	deliveries Deliveries
	starter    WorkflowStarter
	taskQueue  string

	Interval time.Duration // poll interval
	Lease    time.Duration // how long a claimed row is held before another relay may take it
	Batch    int           // rows per poll

	now func() time.Time
}

// NewRelay builds a relay with production defaults.
func NewRelay(outbox Outbox, endpoints Endpoints, deliveries Deliveries, starter WorkflowStarter, taskQueue string) *Relay {
	return &Relay{
		outbox: outbox, endpoints: endpoints, deliveries: deliveries, starter: starter, taskQueue: taskQueue,
		Interval: time.Second, Lease: time.Minute, Batch: 100,
		now: time.Now,
	}
}

// Run drives the relay until ctx is done (a lifecyclekit.Runner).
func (r *Relay) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.Interval)
	defer ticker.Stop()
	for {
		if _, err := r.RelayOnce(ctx); err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "[webhookout] relay pass failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// RelayOnce fans out every currently claimable row and returns how many rows
// it finished (fanned out and deleted). A row whose fan-out failed stays
// claimed; its lease expires and a later pass retries it.
func (r *Relay) RelayOnce(ctx context.Context) (int, error) {
<<<<<<< HEAD
=======
	intents, err := r.deliveries.ListWebhookDispatches(ctx, r.Batch)
	if err != nil {
		return 0, err
	}
	for _, d := range intents {
		if err := StartGeneration(ctx, r.starter, r.taskQueue, d.ID, d.DispatchGeneration); err != nil {
			return 0, err
		}
		if err := r.deliveries.AckWebhookDispatch(ctx, d.ID, d.DispatchGeneration); err != nil {
			return 0, err
		}
	}
>>>>>>> refs/remotes/origin/main
	now := r.now().UTC()
	rows, err := r.outbox.ClaimWebhookOutbox(ctx, now, now.Add(r.Lease), r.Batch)
	if err != nil {
		return 0, err
	}
	byOrg := map[string][]*core.WebhookEndpoint{}
	done := 0
	var errs []error
	for _, row := range rows {
		eps, ok := byOrg[row.OrgID]
		if !ok {
			if eps, err = r.endpoints.ListWebhookEndpointsForOrg(ctx, row.OrgID, true); err != nil {
				errs = append(errs, fmt.Errorf("list webhook endpoints of org %s: %w", row.OrgID, err))
				continue
			}
			byOrg[row.OrgID] = eps
		}
		if err := r.fanOut(ctx, row, eps); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := r.outbox.DeleteWebhookOutboxRow(ctx, row.RunID, row.Seq); err != nil {
			errs = append(errs, err)
			continue
		}
		done++
	}
	return done, errors.Join(errs...)
}

// fanOut records and starts row's delivery to every endpoint that admits it.
func (r *Relay) fanOut(ctx context.Context, row core.WebhookOutboxRow, eps []*core.WebhookEndpoint) error {
	var errs []error
	for _, ep := range eps {
		if !ep.Admits(row.EventType) {
			continue
		}
		d := &core.WebhookDelivery{
			ID: core.WebhookDeliveryID(ep.ID, row.RunID, row.Seq), EndpointID: ep.ID, OrgID: ep.OrgID,
			RunID: row.RunID, Seq: row.Seq, EventType: row.EventType, CreatedAt: r.now().UTC(),
		}
		if _, err := r.deliveries.EnsureWebhookDelivery(ctx, d); err != nil {
			errs = append(errs, err)
			continue
		}
		if err := Start(ctx, r.starter, r.taskQueue, d.ID, false); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
