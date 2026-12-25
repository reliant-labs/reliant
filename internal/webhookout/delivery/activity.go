// Copyright (c) 2025 Reliant Labs
package delivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/reliant-labs/forge/pkg/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/webhookout/signing"
)

// ActivityDeps are the delivery activities' collaborators.
type ActivityDeps struct {
	Endpoints  Endpoints
	Secrets    Secrets
	Deliveries Deliveries
	Events     Events
	Vault      Opener
	// Sender POSTs each attempt (internal/webhookout/sender: through the
	// SSRF guard http/request@1 uses, no redirects).
	Sender Sender
	// Activity records an endpoint the failures disabled; nil logs it
	// (activity.LogWriter).
	Activity activity.Writer
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Activities are the delivery workflow's activities.
type Activities struct {
	d ActivityDeps
}

// NewActivities builds the activities. Every store, the vault and the client
// are required.
func NewActivities(d ActivityDeps) (*Activities, error) {
	if d.Endpoints == nil || d.Secrets == nil || d.Deliveries == nil || d.Events == nil || d.Vault == nil || d.Sender == nil {
		return nil, errors.New("webhook delivery: every store, the vault and the sender are required")
	}
	if d.Activity == nil {
		d.Activity = activity.LogWriter(slog.Default())
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Activities{d: d}, nil
}

func (a *Activities) now() time.Time { return a.d.Now().UTC() }

// Attempt is one delivery attempt (AttemptActivityName). A 2xx settles the
// delivery as succeeded; any other answer, or none, is recorded and returned
// as a retryable error, so Temporal retries it on the delivery workflow's
// schedule. A delivery that cannot be attempted at all (its endpoint deleted
// or disabled, its event purged) is settled as failed, without error.
func (a *Activities) Attempt(ctx context.Context, in DeliveryInput) (*AttemptOutput, error) {
	d, err := a.d.Deliveries.LoadWebhookDelivery(ctx, in.DeliveryID)
	if errors.Is(err, core.ErrWebhookDeliveryNotFound) {
		// Its endpoint was deleted, and the log with it.
		return &AttemptOutput{Status: core.WebhookDeliveryFailed, Note: "the delivery no longer exists"}, nil
	}
	if err != nil {
		return nil, err
	}
	if d.DispatchGeneration != in.Generation || d.Status != core.WebhookDeliveryPending {
		// Settled by an earlier run of this activity whose result was lost.
		return &AttemptOutput{Status: d.Status, Attempt: d.Attempts}, nil
	}
	ep, err := a.d.Endpoints.LoadWebhookEndpoint(ctx, d.EndpointID)
	if errors.Is(err, core.ErrWebhookEndpointNotFound) {
		return &AttemptOutput{Status: core.WebhookDeliveryFailed, Note: "the endpoint no longer exists"}, nil
	}
	if err != nil {
		return nil, err
	}
	if !ep.Enabled {
		return a.giveUp(ctx, d, "the endpoint is disabled")
	}
	ev, err := a.d.Events.LoadRunLogEvent(ctx, d.RunID, d.Seq)
	if errors.Is(err, core.ErrRunLogEventNotFound) {
		return a.giveUp(ctx, d, "the run event no longer exists")
	}
	if err != nil {
		return nil, err
	}
	body, err := Body(ev)
	if err != nil {
		return nil, err
	}
	keys, err := a.keys(ctx, ep)
	if err != nil {
		return nil, err
	}

	at := a.now()
	code, sendErr := a.send(ctx, ep.URL, d.ID, keys, at, body)
	latency := a.now().Sub(at)
	succeeded := sendErr == nil && code >= 200 && code < 300
	rec := core.WebhookDeliveryAttempt{
		DeliveryID: d.ID, DispatchGeneration: in.Generation, AttemptedAt: at, LatencyMs: int(latency.Milliseconds()), Succeeded: succeeded,
	}
	if code != 0 {
		rec.StatusCode = &code
	}
	switch {
	case sendErr != nil:
		rec.Error = sendErr.Error()
	case !succeeded:
		rec.Error = "the endpoint answered " + strconv.Itoa(code)
	}
	n, err := a.d.Deliveries.RecordWebhookDeliveryAttempt(ctx, rec)
	if err != nil {
		return nil, err
	}
	if err := a.d.Endpoints.MarkWebhookEndpointAttempt(ctx, ep.ID, succeeded, at); err != nil {
		return nil, err
	}
	if succeeded {
		return &AttemptOutput{Status: core.WebhookDeliverySucceeded, StatusCode: code, Attempt: n}, nil
	}
	return nil, temporal.NewApplicationError(fmt.Sprintf("attempt %d: %s", n, rec.Error), attemptFailedErrType)
}

// giveUp settles d as failed for reason.
func (a *Activities) giveUp(ctx context.Context, d *core.WebhookDelivery, reason string) (*AttemptOutput, error) {
	if err := a.d.Deliveries.FailWebhookDeliveryGeneration(ctx, d.ID, d.DispatchGeneration, reason, a.now()); err != nil {
		return nil, err
	}
	return &AttemptOutput{Status: core.WebhookDeliveryFailed, Attempt: d.Attempts, Note: reason}, nil
}

// keys opens the endpoint's active signing secrets, newest first.
func (a *Activities) keys(ctx context.Context, ep *core.WebhookEndpoint) ([][]byte, error) {
	secrets, err := a.d.Secrets.ListActiveWebhookEndpointSecrets(ctx, ep.ID, a.now())
	if err != nil {
		return nil, err
	}
	if len(secrets) == 0 {
		return nil, fmt.Errorf("webhook endpoint %s has no active signing secret", ep.ID)
	}
	keys := make([][]byte, 0, len(secrets))
	for _, s := range secrets {
		plain, err := a.d.Vault.Open(ctx, vault.OrgTenant(ep.OrgID), s.SecretSealed, SecretAAD(ep.ID, s.ID))
		if err != nil {
			return nil, fmt.Errorf("open webhook endpoint secret %s: %w", s.ID, err)
		}
		key, err := signing.DecodeSecret(string(plain))
		clear(plain)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
}

// send POSTs body to url, signed with every key, and returns the response's
// status code (0 when none came).
func (a *Activities) send(ctx context.Context, url, deliveryID string, keys [][]byte, at time.Time, body []byte) (int, error) {
	defer func() {
		for _, k := range keys {
			clear(k)
		}
	}()
	h := http.Header{}
	if err := signing.Headers(h, keys, MessageID(deliveryID), at, body); err != nil {
		return 0, err
	}
	return a.d.Sender.Post(ctx, url, h, body)
}

// Settle settles a delivery whose retries ran out (SettleActivityName) as
// failed, and disables its endpoint if every attempt to it has failed for
// RetryWindow: the endpoint keeps failing, not this one event. The disable is
// recorded on the activity stream.
func (a *Activities) Settle(ctx context.Context, in SettleInput) error {
	d, err := a.d.Deliveries.LoadWebhookDelivery(ctx, in.DeliveryID)
	if errors.Is(err, core.ErrWebhookDeliveryNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if d.DispatchGeneration != in.Generation || d.Status != core.WebhookDeliveryPending {
		return nil
	}
	now := a.now()
	if err := a.d.Deliveries.FailWebhookDeliveryGeneration(ctx, d.ID, in.Generation, in.Reason, now); err != nil {
		return err
	}
	ep, err := a.d.Endpoints.DisableFailingWebhookEndpoint(ctx, d.EndpointID, now.Add(-RetryWindow), now)
	if err != nil || ep == nil {
		return err
	}
	ev := activity.Event{
		OccurredAt: now,
		Scope:      ep.OrgID,
		Actor:      activity.System("webhooks"),
		Verb:       "disable",
		Target:     activity.Target{Kind: "webhook_endpoint", ID: ep.ID, Label: ep.URL},
		Via:        "webhooks",
		Detail:     map[string]string{"reason": core.WebhookDisabledFailing, "delivery_id": d.ID},
	}
	if ep.FailingSince != nil {
		ev.Detail["failing_since"] = ep.FailingSince.UTC().Format(time.RFC3339)
	}
	if err := activity.Record(ctx, a.d.Activity, ev); err != nil {
		// The endpoint is disabled either way; the record is the audit trail.
		logging.WarnContext(ctx, "[webhookout] could not record a webhook endpoint's automatic disable",
			"endpoint_id", ep.ID, "error", err)
	}
	return nil
}
