// Copyright (c) 2025 Reliant Labs

// Package webhookout manages Reliant Engine's webhooks out: an org's webhook
// endpoints (url, event-type filter, enabled), their signing secrets (sealed by
// the vault, shown once, rotated with an overlap window), and the delivery log
// with manual redelivery. Delivery itself is internal/webhookout/delivery's.
// dev-docs/design/webhooks-out.md has the design.
//
// Every method acts for a Caller in one org. The org's owners and admins, and
// the org's service accounts (Engine app keys), manage its endpoints; nobody
// reaches another org's endpoint, which answers NotFound so its existence is
// not disclosed.
package webhookout

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/db/core"
<<<<<<< HEAD
	"github.com/reliant-labs/reliant/internal/logging"
=======
>>>>>>> refs/remotes/origin/main
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/webhookout/delivery"
	"github.com/reliant-labs/reliant/internal/webhookout/signing"
)

// Limits on what an org may register.
const (
	MaxEndpointsPerOrg = 20
	MaxURLLength       = 2048
	MaxDescription     = 500
	// DefaultOverlap is how long a rotated-out secret keeps signing, so a
	// receiver can move to the new one; MaxOverlap is the longest a rotation
	// may ask for.
	DefaultOverlap = 24 * time.Hour
	MaxOverlap     = 7 * 24 * time.Hour
	// DefaultPageSize and MaxPageSize bound ListDeliveries; AttemptsPerDelivery
	// is how many of each delivery's latest attempts it returns.
	DefaultPageSize     = 50
	MaxPageSize         = 200
	AttemptsPerDelivery = 10
)

// Deps holds the service's collaborators.
//
// Every store, the vault and the starter are required, but New refuses a nil
// one with an error: hence forge:optional-dep, which lets the generated test
// factory build the package with none.
type Deps struct {
	// forge:optional-dep
	Endpoints Endpoints
	// forge:optional-dep
	Secrets Secrets
	// forge:optional-dep
	Deliveries Deliveries
	// forge:optional-dep
	Attempts Attempts
	// forge:optional-dep
	Vault Sealer
	// forge:optional-dep
	Starter Starter
	// URLs refuses an endpoint URL the deployment may not reach
	// (netguard.ForDeployment); nil refuses nothing beyond the URL's shape.
	// Delivery dials through the guard regardless.
	//
	// forge:optional-dep
	URLs URLChecker
	// Principals tells a service account (an Engine app key) apart; nil
	// admits only the org's owners and admins.
	//
	// forge:optional-dep
	Principals Principals
	// Now is the clock; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
}

//forge:contract
type service struct {
	// Set by New, never nil: the required deps, held apart from the
	// optional ones it read.
	endpoints  Endpoints
	secrets    Secrets
	deliveries Deliveries
	attempts   Attempts
	vault      Sealer
	starter    Starter
	urls       URLChecker
	principals Principals
	clock      func() time.Time
}

// New creates the service over deps.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Endpoints == nil || deps.Secrets == nil || deps.Deliveries == nil || deps.Attempts == nil ||
		deps.Vault == nil || deps.Starter == nil {
		return nil, errors.New("webhookout: every store, the vault and the starter are required")
	}
	s := &service{
		endpoints: deps.Endpoints, secrets: deps.Secrets, deliveries: deps.Deliveries, attempts: deps.Attempts,
		vault: deps.Vault, starter: deps.Starter, urls: deps.URLs, principals: deps.Principals, clock: deps.Now,
	}
	if s.clock == nil {
		s.clock = time.Now
	}
	return s, nil
}

// Caller is who acts, and in which org.
type Caller struct {
	UserID string
	OrgID  string
}

// EndpointInput is a new endpoint.
type EndpointInput struct {
	URL         string
	Description string
	// EventTypes is the filter; empty delivers every type.
	EventTypes []core.RunLogEventType
	// Disabled creates the endpoint disabled.
	Disabled bool
}

// EndpointPatch changes an endpoint; a nil field is left as it is.
type EndpointPatch struct {
	URL         *string
	Description *string
	EventTypes  *[]core.RunLogEventType
	Enabled     *bool
}

// DeliveryFilter narrows and pages ListDeliveries.
type DeliveryFilter struct {
	// Status keeps one status; "" is every one.
	Status    core.WebhookDeliveryStatus
	PageToken string
	// PageSize is DefaultPageSize when <= 0, never more than MaxPageSize.
	PageSize int
}

// Delivery is one delivery with its latest attempts, newest first.
type Delivery struct {
	*core.WebhookDelivery
	// MessageID is the webhook-id it is sent with.
	MessageID string
	Attempts  []core.WebhookDeliveryAttempt
}

// DeliveryPage is one page of an endpoint's deliveries, newest first.
type DeliveryPage struct {
	Deliveries    []Delivery
	NextPageToken string
}

func (s *service) now() time.Time { return s.clock().UTC() }

// authorize decides whether c may manage c.OrgID's webhook endpoints: a live
// member of the org (and through no credential bound to another org) that is
// either the org's service account or an owner or admin acting as a person.
// An endpoint receives every run's events in the org, whoever started the run,
// so a plain member may not register one.
func (s *service) authorize(ctx context.Context, c Caller) error {
	if c.UserID == "" || c.OrgID == "" {
		return svcerr.PermissionDenied("an organization is required to manage webhook endpoints")
	}
	if err := orgs.RequireMember(ctx, c.UserID, c.OrgID); err != nil {
		return err
	}
	if s.principals != nil && s.principals.IsServiceAccount(ctx) {
		return nil
	}
	return orgs.RequireAdmin(ctx, c.UserID, c.OrgID, "manage the organization's webhook endpoints")
}

// endpoint loads id for c: another org's endpoint is NotFound, like a missing
// one.
func (s *service) endpoint(ctx context.Context, c Caller, id string) (*core.WebhookEndpoint, error) {
	if id == "" {
		return nil, svcerr.InvalidArgument("endpoint_id is required")
	}
	ep, err := s.endpoints.LoadWebhookEndpoint(ctx, id)
	if errors.Is(err, core.ErrWebhookEndpointNotFound) || (err == nil && ep.OrgID != c.OrgID) {
		return nil, svcerr.NotFound("webhook endpoint")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the webhook endpoint"))
	}
	return ep, nil
}

// CreateEndpoint registers an endpoint in c's org and returns it with its
// signing secret ("whsec_..."). The secret is shown only here: it is stored
// sealed, and no read returns it.
func (s *service) CreateEndpoint(ctx context.Context, c Caller, in EndpointInput) (*core.WebhookEndpoint, string, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, "", err
	}
	u, err := s.checkURL(ctx, in.URL)
	if err != nil {
		return nil, "", err
	}
	types, err := checkEventTypes(in.EventTypes)
	if err != nil {
		return nil, "", err
	}
	if err := checkDescription(in.Description); err != nil {
		return nil, "", err
	}
	existing, err := s.endpoints.ListWebhookEndpointsForOrg(ctx, c.OrgID, false)
	if err != nil {
		return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to read webhook endpoints"))
	}
	if len(existing) >= MaxEndpointsPerOrg {
		return nil, "", svcerr.FailedPrecondition("an organization may register at most 20 webhook endpoints")
	}
	now := s.now()
	ep := &core.WebhookEndpoint{
		ID: newID("whe_"), OrgID: c.OrgID, CreatedBy: c.UserID, URL: u, Description: in.Description,
		EventTypes: types, Enabled: !in.Disabled, CreatedAt: now, UpdatedAt: now,
	}
	if in.Disabled {
		ep.DisabledReason, ep.DisabledAt = core.WebhookDisabledByUser, &now
	}
	secret, row, err := s.newSecret(ctx, ep, now)
	if err != nil {
		return nil, "", err
	}
	if err := s.endpoints.InsertWebhookEndpoint(ctx, ep, row); err != nil {
		return nil, "", svcerr.WrapOr(err, svcerr.Internal("failed to create the webhook endpoint"))
	}
	return ep, secret, nil
}

// newSecret generates a secret for ep and seals it under ep's org.
func (s *service) newSecret(ctx context.Context, ep *core.WebhookEndpoint, now time.Time) (string, *core.WebhookEndpointSecret, error) {
	secret, err := signing.NewSecret()
	if err != nil {
		return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to generate a signing secret"))
	}
	row := &core.WebhookEndpointSecret{ID: newID("whs_"), EndpointID: ep.ID, OrgID: ep.OrgID, CreatedAt: now}
	row.SecretSealed, err = s.vault.Seal(ctx, vault.OrgTenant(ep.OrgID), []byte(secret), delivery.SecretAAD(ep.ID, row.ID))
	if err != nil {
		return "", nil, svcerr.WrapOr(err, svcerr.Internal("failed to seal the signing secret"))
	}
	return secret, row, nil
}

// ListEndpoints lists c's org's endpoints, oldest first.
func (s *service) ListEndpoints(ctx context.Context, c Caller) ([]*core.WebhookEndpoint, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	eps, err := s.endpoints.ListWebhookEndpointsForOrg(ctx, c.OrgID, false)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read webhook endpoints"))
	}
	return eps, nil
}

// GetEndpoint reads one of c's org's endpoints.
func (s *service) GetEndpoint(ctx context.Context, c Caller, id string) (*core.WebhookEndpoint, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	return s.endpoint(ctx, c, id)
}

// UpdateEndpoint changes an endpoint. Enabling one clears why it was disabled
// and its failure streak, so a fixed receiver starts afresh; disabling one
// stops its deliveries in flight at their next attempt.
func (s *service) UpdateEndpoint(ctx context.Context, c Caller, id string, p EndpointPatch) (*core.WebhookEndpoint, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	ep, err := s.endpoint(ctx, c, id)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if p.URL != nil {
		if ep.URL, err = s.checkURL(ctx, *p.URL); err != nil {
			return nil, err
		}
	}
	if p.Description != nil {
		if err := checkDescription(*p.Description); err != nil {
			return nil, err
		}
		ep.Description = *p.Description
	}
	if p.EventTypes != nil {
		if ep.EventTypes, err = checkEventTypes(*p.EventTypes); err != nil {
			return nil, err
		}
	}
	if p.Enabled != nil && *p.Enabled != ep.Enabled {
		ep.Enabled = *p.Enabled
		if ep.Enabled {
			ep.DisabledReason, ep.DisabledAt, ep.FailingSince = "", nil, nil
		} else {
			ep.DisabledReason, ep.DisabledAt = core.WebhookDisabledByUser, &now
		}
	}
	ep.UpdatedAt = now
	if err := s.endpoints.SaveWebhookEndpoint(ctx, ep); err != nil {
		if errors.Is(err, core.ErrWebhookEndpointNotFound) {
			return nil, svcerr.NotFound("webhook endpoint")
		}
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to update the webhook endpoint"))
	}
	return ep, nil
}

// DeleteEndpoint deletes an endpoint with its secrets and delivery log. Its
// deliveries in flight end at their next attempt.
func (s *service) DeleteEndpoint(ctx context.Context, c Caller, id string) error {
	if err := s.authorize(ctx, c); err != nil {
		return err
	}
	if _, err := s.endpoint(ctx, c, id); err != nil {
		return err
	}
	if err := s.endpoints.RemoveWebhookEndpoint(ctx, id); err != nil {
		if errors.Is(err, core.ErrWebhookEndpointNotFound) {
			return svcerr.NotFound("webhook endpoint")
		}
		return svcerr.WrapOr(err, svcerr.Internal("failed to delete the webhook endpoint"))
	}
	return nil
}

// RotateSecret gives an endpoint a new signing secret and returns it (shown
// only here) with the time the previous one stops signing. Until then every
// delivery carries both signatures, so a receiver can switch with no failed
// verification. overlap nil is DefaultOverlap; 0 retires the previous secret
// at once (a leaked one).
func (s *service) RotateSecret(ctx context.Context, c Caller, id string, overlap *time.Duration) (string, time.Time, error) {
	if err := s.authorize(ctx, c); err != nil {
		return "", time.Time{}, err
	}
	window := DefaultOverlap
	if overlap != nil {
		window = *overlap
	}
	if window < 0 || window > MaxOverlap {
		return "", time.Time{}, svcerr.InvalidArgument("the overlap must be between 0 and 7 days")
	}
	ep, err := s.endpoint(ctx, c, id)
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.now()
	secret, row, err := s.newSecret(ctx, ep, now)
	if err != nil {
		return "", time.Time{}, err
	}
	until := now.Add(window)
	if err := s.secrets.RotateWebhookEndpointSecret(ctx, row, until, now); err != nil {
		return "", time.Time{}, svcerr.WrapOr(err, svcerr.Internal("failed to rotate the signing secret"))
	}
	return secret, until, nil
}

// ListDeliveries lists an endpoint's deliveries, newest first, each with its
// latest attempts.
func (s *service) ListDeliveries(ctx context.Context, c Caller, endpointID string, f DeliveryFilter) (*DeliveryPage, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	if _, err := s.endpoint(ctx, c, endpointID); err != nil {
		return nil, err
	}
	switch f.Status {
	case "", core.WebhookDeliveryPending, core.WebhookDeliverySucceeded, core.WebhookDeliveryFailed:
	default:
		return nil, svcerr.InvalidArgument("unknown delivery status " + string(f.Status))
	}
	size := f.PageSize
	switch {
	case size <= 0:
		size = DefaultPageSize
	case size > MaxPageSize:
		size = MaxPageSize
	}
	before, beforeID, err := decodePageToken(f.PageToken)
	if err != nil {
		return nil, err
	}
	rows, err := s.deliveries.ListWebhookDeliveriesForEndpoint(ctx, endpointID, f.Status, before, beforeID, size+1)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read webhook deliveries"))
	}
	page := &DeliveryPage{}
	if len(rows) > size {
		rows = rows[:size]
		last := rows[size-1]
		page.NextPageToken = encodePageToken(last.CreatedAt, last.ID)
	}
	ids := make([]string, len(rows))
	for i, d := range rows {
		ids[i] = d.ID
	}
	attempts, err := s.attempts.ListWebhookDeliveryAttempts(ctx, ids, AttemptsPerDelivery)
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read webhook delivery attempts"))
	}
	byDelivery := map[string][]core.WebhookDeliveryAttempt{}
	for _, a := range attempts {
		byDelivery[a.DeliveryID] = append(byDelivery[a.DeliveryID], a)
	}
	for _, d := range rows {
		page.Deliveries = append(page.Deliveries, Delivery{WebhookDelivery: d, MessageID: delivery.MessageID(d.ID), Attempts: byDelivery[d.ID]})
	}
	return page, nil
}

// Redeliver sends a delivery again: it is reopened as pending and its
// workflow runs anew under the same id, so it carries the same webhook-id and
// a receiver that already processed it can tell. A delivery still in flight is
// FailedPrecondition; one to a disabled endpoint is too (enable it first).
func (s *service) Redeliver(ctx context.Context, c Caller, deliveryID string) (*core.WebhookDelivery, error) {
	if err := s.authorize(ctx, c); err != nil {
		return nil, err
	}
	if deliveryID == "" {
		return nil, svcerr.InvalidArgument("delivery_id is required")
	}
	d, err := s.deliveries.LoadWebhookDelivery(ctx, deliveryID)
	if errors.Is(err, core.ErrWebhookDeliveryNotFound) || (err == nil && d.OrgID != c.OrgID) {
		return nil, svcerr.NotFound("webhook delivery")
	}
	if err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the webhook delivery"))
	}
	ep, err := s.endpoint(ctx, c, d.EndpointID)
	if err != nil {
		return nil, err
	}
	if !ep.Enabled {
		return nil, svcerr.FailedPrecondition("the webhook endpoint is disabled; enable it before redelivering")
	}
	if d.Status == core.WebhookDeliveryPending {
		return nil, svcerr.FailedPrecondition("the delivery is still in flight")
	}
	if err := s.deliveries.ReopenWebhookDelivery(ctx, d.ID); err != nil {
		return nil, svcerr.WrapOr(err, svcerr.Internal("failed to reopen the webhook delivery"))
	}
<<<<<<< HEAD
	if err := s.starter.StartDelivery(ctx, d.ID, true); err != nil {
		if errors.Is(err, delivery.ErrDeliveryInFlight) {
			return nil, svcerr.FailedPrecondition("the delivery is still in flight")
		}
		// No workflow started, so nothing would ever settle the reopened
		// row, and every later Redeliver would be refused as in flight.
		// Put it back as it was, so "try again" can be tried again.
		if uerr := s.deliveries.UnreopenWebhookDelivery(context.WithoutCancel(ctx), d.ID, d.Status, d.CompletedAt); uerr != nil {
			logging.WarnContext(ctx, "could not undo a webhook redelivery whose workflow did not start; the delivery stays pending",
				"delivery_id", d.ID, "error", uerr)
		}
		return nil, svcerr.WrapOr(err, svcerr.Unavailable("failed to start the redelivery; try again"))
	}
	d.Status, d.CompletedAt = core.WebhookDeliveryPending, nil
=======
	// Reopening atomically records a durable generation. The relay starts it
	// and acknowledges only that generation, including after an ambiguous start.
	d.Status, d.CompletedAt = core.WebhookDeliveryPending, nil
	d.DispatchGeneration++
	d.DispatchPending = true
>>>>>>> refs/remotes/origin/main
	return d, nil
}

// checkURL validates an endpoint URL and returns it normalized: absolute
// https, a host, no credentials or fragment, and a destination the deployment
// may reach (URLs).
func (s *service) checkURL(ctx context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", svcerr.InvalidArgument("url is required")
	}
	if len(raw) > MaxURLLength {
		return "", svcerr.InvalidArgument("url is longer than 2048 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return "", svcerr.InvalidArgument("url must be an absolute https URL")
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", svcerr.InvalidArgument("url must use https")
	}
	if u.User != nil {
		return "", svcerr.InvalidArgument("url must not carry credentials; verify deliveries by their signature instead")
	}
	if u.Fragment != "" {
		return "", svcerr.InvalidArgument("url must not have a fragment")
	}
	u.Scheme = "https"
	if s.urls != nil {
		if err := s.urls.CheckURL(ctx, u.String()); err != nil {
			return "", svcerr.InvalidArgument("url is not reachable from Reliant: " + err.Error())
		}
	}
	return u.String(), nil
}

// checkEventTypes validates a filter against the closed run event set,
// dropping repeats and keeping the caller's order.
func checkEventTypes(types []core.RunLogEventType) ([]core.RunLogEventType, error) {
	out := make([]core.RunLogEventType, 0, len(types))
	for _, t := range types {
		if !slices.Contains(core.RunLogEventTypes, t) {
			return nil, svcerr.InvalidArgument("unknown event type " + string(t))
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out, nil
}

func checkDescription(d string) error {
	if len(d) > MaxDescription {
		return svcerr.InvalidArgument("description is longer than 500 characters")
	}
	return nil
}

func newID(prefix string) string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func encodePageToken(createdAt time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(createdAt.UTC().Format(time.RFC3339Nano) + "|" + id))
}

func decodePageToken(tok string) (time.Time, string, error) {
	if tok == "" {
		return time.Time{}, "", nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil {
		return time.Time{}, "", svcerr.InvalidArgument("invalid page_token")
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	at, perr := time.Parse(time.RFC3339Nano, ts)
	if !ok || perr != nil || id == "" {
		return time.Time{}, "", svcerr.InvalidArgument("invalid page_token")
	}
	return at, id, nil
}
