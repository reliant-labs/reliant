// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/integrations/webhook/linear"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
)

// LinearProvider receives the Reliant Linear app's webhook at
// POST <PUBLIC_URL>/integrations/linear/events.
//
// Linear creates the app's webhook in every workspace that authorizes it,
// all signed with the app's one secret (RELIANT_LINEAR_WEBHOOK_SECRET), so a
// delivery carries a whole workspace's changes. Its events are
// AccessRequired: each names its team, and reaches only triggers whose owner
// can see that team AND whose own connection is to that workspace; an event
// whose team the payload does not name is dropped by the parser.
//
//   - Verify: Linear-Signature is the hex HMAC-SHA256 of the raw body,
//     compared in constant time; then the body's own webhookTimestamp (it is
//     signed; the Linear-Timestamp header is not) must be within
//     LinearReplayWindow of now.
//   - Dedupe: Delivery.ID is the Linear-Delivery header, for ordinary
//     duplicates. The header is unsigned, so each event's DeliveryID is a
//     hash of the signed body without its timestamp, which is what stops a
//     replay under a new header.
//   - A type or action no trigger listens to is acked with no events.
//   - OAuthApp revoked (the app uninstalled from a workspace) revokes every
//     grant in that workspace.
type LinearProvider struct {
	secret []byte
}

// LinearReplayWindow is how far a delivery's signed webhookTimestamp may be
// from now, either way. Linear recommends one minute; five matches the plan
// and the other providers. Linear retries a failed delivery after 1 minute,
// 1 hour and 6 hours, and does not document whether a retry carries a new
// webhookTimestamp: if it does not, this window refuses the last two
// retries. Every refusal for age is counted
// (reliant_trigger_inbox_rejections_total{provider="linear",reason="stale"})
// and logged with its age, so the live check can settle it; widening to 7
// hours is then safe, because each event's DeliveryID dedupes every retry.
const LinearReplayWindow = 5 * time.Minute

// NewLinearProvider builds the provider over the app's webhook secret.
func NewLinearProvider(secret string) *LinearProvider {
	return &LinearProvider{secret: []byte(secret)}
}

// ID implements Provider.
func (p *LinearProvider) ID() string { return linear.ProviderID }

// AccessRouting implements AccessRouted: every Linear event is about a team,
// and teams can be private.
func (p *LinearProvider) AccessRouting() AccessRouting { return AccessRequired }

// Verify implements Provider. Neither the secret nor the body is ever logged.
func (p *LinearProvider) Verify(ctx context.Context, req *Request) error {
	if len(p.secret) == 0 {
		return fmt.Errorf("linear: no webhook secret configured")
	}
	sig := strings.TrimSpace(req.Header.Get(linear.SignatureHeader))
	got, err := hex.DecodeString(sig)
	if sig == "" || err != nil || len(got) != sha256.Size {
		linearRejected("signature")
		return fmt.Errorf("%w: missing or malformed %s", ErrUnauthorized, linear.SignatureHeader)
	}
	mac := hmac.New(sha256.New, p.secret)
	mac.Write(req.Body)
	if !hmac.Equal(got, mac.Sum(nil)) {
		linearRejected("signature")
		return fmt.Errorf("%w: %s does not match", ErrUnauthorized, linear.SignatureHeader)
	}
	sent, err := linear.Timestamp(req.Body)
	if err != nil {
		linearRejected("timestamp")
		return fmt.Errorf("%w: no signed webhookTimestamp", ErrUnauthorized)
	}
	now := req.ReceivedAt
	if now.IsZero() {
		now = time.Now()
	}
	age := now.Sub(sent)
	if age > LinearReplayWindow || age < -LinearReplayWindow {
		linearRejected("stale")
		logging.WarnContext(ctx, "linear delivery is outside the replay window; refused",
			"provider", linear.ProviderID, "age_seconds", int64(age.Seconds()),
			"window_seconds", int64(LinearReplayWindow.Seconds()),
			"delivery", strings.TrimSpace(req.Header.Get(linear.DeliveryHeader)))
		return fmt.Errorf("%w: webhookTimestamp is %s from now, outside the replay window", ErrUnauthorized, age.Round(time.Second))
	}
	return nil
}

func linearRejected(reason string) {
	observability.TriggerDeliveryRejections.WithLabelValues(linear.ProviderID, reason).Inc()
}

// Parse implements Provider.
func (p *LinearProvider) Parse(ctx context.Context, req *Request) (*Delivery, error) {
	parsed, err := linear.Parse(req.Body)
	if err != nil {
		return nil, err
	}
	if parsed.Dropped != 0 {
		logging.InfoContext(ctx, "linear changes with no team in their payload were not turned into events",
			"provider", linear.ProviderID, "dropped", parsed.Dropped)
	}
	delivery := strings.TrimSpace(req.Header.Get(linear.DeliveryHeader))
	if delivery == "" {
		// Every Linear delivery carries one; without it a duplicate could
		// only be caught per event, so nothing is accepted that lacks it.
		return nil, fmt.Errorf("linear: no %s header", linear.DeliveryHeader)
	}
	out := &Delivery{ID: delivery, Revocations: parsed.Revocations}
	for _, ev := range parsed.Events {
		out.Events = append(out.Events, Event{
			Type:        ev.Type,
			AccountKey:  ev.AccountKey,
			ResourceKey: ev.ResourceKey,
			DeliveryID:  ev.DeliveryID,
			OccurredAt:  ev.OccurredAt,
			Attributes:  ev.Attributes,
			Data:        ev.Data,
			Sender:      ev.Sender,
			Echo:        ev.Echo,
		})
	}
	return out, nil
}

var (
	_ Provider     = (*LinearProvider)(nil)
	_ AccessRouted = (*LinearProvider)(nil)
)
