// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/vault"
)

// EventsStore is what the app-level receiver reads. Stores satisfies it.
type EventsStore interface {
	// ListIntegrationTriggers lists every enabled integration trigger for
	// one integration whose connection is its own owner's.
	ListIntegrationTriggers(ctx context.Context, integration string) ([]*core.IntegrationTriggerRoute, error)
	// ListAccessRoutedTriggers lists the enabled integration triggers whose
	// owner holds an access grant for (account, resource) refreshed at or
	// after freshAfter.
	ListAccessRoutedTriggers(ctx context.Context, integration, account, resource string, freshAfter time.Time) ([]*core.Trigger, error)
	// RevokeIntegrationAccess deletes the grants a revocation names.
	RevokeIntegrationAccess(ctx context.Context, integration string, rev core.IntegrationAccessRevocation) (int64, error)
}

// AccessFreshness is how recently an access grant must have been confirmed
// for an access-gated event to route through it. Grants are refreshed every
// accessrefresh.RefreshInterval while their owner has a trigger, so a healthy grant
// is never near this; one older than it means refreshing has been failing,
// and access nobody has re-confirmed in that long is not trusted.
const AccessFreshness = core.IntegrationAccessFreshness

// EventsOptions configures the app-level receiver.
type EventsOptions struct {
	Store    EventsStore
	Intake   Intake
	Inbox    ReceiptStore
	Registry *Registry
	// PublicURL is this server's externally reachable base (PUBLIC_URL).
	// Required: a provider signs the URL it was given, and without the base
	// there is nothing to verify against.
	PublicURL string
	// ConnectionSecrets opens a connection's stored credential, for providers
	// whose deliveries are signed per connection (ConnectionSigned). Nil
	// means such providers cannot be verified, and their deliveries are
	// answered 503.
	ConnectionSecrets ConnectionSecrets
	// AutoPause pauses a trigger whose org's policy does not allow its
	// integration (control-plane docs/design/org-policies.md §4.3); the
	// event is not routed to it either way. Nil judges without pausing.
	AutoPause *triggers.AutoPause
}

// ConnectionSecrets opens the stored secret of one connection, for its owner
// only: a connection that is not userID's opens nothing. Satisfied by
// *connections.TokenSource.
type ConnectionSecrets interface {
	Token(ctx context.Context, userID, connectionID string) (vault.Secret, error)
}

// EventsReceiver serves POST /integrations/{provider}/events.
type EventsReceiver struct {
	opts EventsOptions
	base *url.URL
	now  func() time.Time
	// stepTimeout and deliveryTimeout are recordTimeout and deliveryTimeout;
	// tests shorten them.
	stepTimeout, deliveryTimeout time.Duration
}

// NewEventsReceiver builds the app-level receiver.
func NewEventsReceiver(opts EventsOptions) *EventsReceiver {
	return &EventsReceiver{
		opts: opts, base: parsePublicBase(opts.PublicURL), now: time.Now,
		stepTimeout: recordTimeout, deliveryTimeout: deliveryTimeout,
	}
}

// Register mounts the route.
func (e *EventsReceiver) Register(handle func(pattern string, handler http.Handler)) {
	handle("POST /integrations/{provider}/events", http.HandlerFunc(e.serve))
}

func (e *EventsReceiver) serve(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	providerID := r.PathValue("provider")
	provider, ok := e.opts.Registry.Provider(providerID)
	if !ok {
		writeStatus(w, http.StatusNotFound, "not found")
		return
	}
	if e.base == nil {
		writeStatus(w, http.StatusServiceUnavailable, "this server has no PUBLIC_URL, so provider deliveries cannot be verified")
		return
	}

	body, err := readBody(r)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeStatus(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("body exceeds %d bytes", MaxBodyBytes))
			return
		}
		writeStatus(w, http.StatusBadRequest, "could not read body")
		return
	}
	req := &Request{
		PublicURL:  publicURL(e.base, r),
		Method:     r.Method,
		Header:     r.Header.Clone(),
		Body:       body,
		ReceivedAt: e.now().UTC(),
	}
	if isForm(r.Header) {
		if form, err := url.ParseQuery(string(body)); err == nil {
			req.Form = form
		}
	}

	if signed, ok := provider.(ConnectionSigned); ok {
		e.serveConnectionSigned(w, r, signed, req)
		return
	}

	if err := provider.Verify(ctx, req); err != nil {
		if errors.Is(err, ErrUnauthorized) {
			logging.WarnContext(r.Context(), "integration delivery failed verification", "provider", providerID, "error", err)
			writeStatus(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		logging.ErrorContext(r.Context(), "integration delivery could not be verified", "provider", providerID, "error", err)
		writeStatus(w, http.StatusInternalServerError, "verification error")
		return
	}
	delivery, err := provider.Parse(ctx, req)
	if err != nil {
		logging.WarnContext(r.Context(), "integration delivery could not be parsed", "provider", providerID, "error", err)
		writeStatus(w, http.StatusBadRequest, "could not parse delivery")
		return
	}
	if delivery == nil {
		delivery = &Delivery{}
	}
	if delivery.Respond != nil {
		writeResponse(w, delivery.Respond)
		return
	}
	delivery.Events = scopeAccessEvents(ctx, provider, delivery.Events)

	e.recordAndAck(ctx, w, providerID, delivery, nil, req.ReceivedAt)
}

// recordAndAck commits a verified delivery and its revocations before
// replying. Without an inbox, it applies revocations and routes inline, with
// a whole-delivery cap and a separate deadline for each step. Both paths
// retain request values without inheriting the sender's cancellation.
func (e *EventsReceiver) recordAndAck(reqCtx context.Context, w http.ResponseWriter, providerID string, delivery *Delivery, verified []*core.IntegrationTriggerRoute, receivedAt time.Time) {
	if e.opts.Inbox != nil {
		ctx, cancel := recordingContext(reqCtx)
		defer cancel()
		if len(delivery.Events) != 0 || len(delivery.Revocations) != 0 {
			receipt, err := newIntegrationReceipt(providerID, delivery, verified, receivedAt)
			var created bool
			if err == nil {
				created, err = e.opts.Inbox.RecordTriggerDelivery(ctx, receipt, delivery.Revocations)
			}
			recordReceiptMetric(core.TriggerDeliveryIntegration, created, err)
			if err != nil {
				logging.ErrorContext(ctx, "integration inbox receipt failed", "provider", providerID, "receipt_id", receipt.ID)
				writeStatus(w, http.StatusServiceUnavailable, "could not record the delivery; retry")
				return
			}
		}
		ackDelivery(w, delivery)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(reqCtx), e.deliveryTimeout)
	defer cancel()
	// Revocations first: an event in the same delivery routes under the
	// reduced access. A failure here is a 503 like a routing failure — the
	// receiver must not ack a revocation it did not apply.
	stepCtx, cancelStep := e.step(ctx)
	err := e.revoke(stepCtx, providerID, delivery.Revocations)
	cancelStep()
	if err != nil {
		logging.ErrorContext(ctx, "integration access revocation could not be applied", "provider", providerID, "error", err)
		writeStatus(w, http.StatusServiceUnavailable, "could not record the delivery; retry")
		return
	}
	if err := e.route(ctx, providerID, delivery.Events, verified, nil); err != nil {
		// A partial failure still recorded what it could. Asking the sender
		// to retry is right: the recorded half dedupes.
		logging.ErrorContext(ctx, "integration delivery could not be fully recorded", "provider", providerID, "error", err)
		writeStatus(w, http.StatusServiceUnavailable, "could not record the delivery; retry")
		return
	}
	ackDelivery(w, delivery)
}

func ackDelivery(w http.ResponseWriter, delivery *Delivery) {
	if delivery.Ack != nil {
		writeResponse(w, delivery.Ack)
		return
	}
	writeStatus(w, http.StatusOK, "ok")
}

// step bounds one step of recording a delivery (recordAndAck): ctx, the
// delivery's context, with a recordTimeout of its own.
func (e *EventsReceiver) step(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, e.stepTimeout)
}

// serveConnectionSigned verifies a delivery signed with a per-connection
// secret (see ConnectionSigned) and routes it through only the connections
// whose secret verified it.
//
// The candidates are the routes the store returns for this integration —
// enabled triggers whose connection is their owner's own, live, and records
// the account the delivery claims. Each distinct connection's secret is
// opened for its owner and tried; a connection that cannot be opened, or
// whose secret does not verify, contributes nothing. The claimed account
// only narrows the search: it is inside the signed payload, so a forged one
// either names an account whose secrets cannot sign the forgery, or one with
// no candidates at all — both are a 401.
func (e *EventsReceiver) serveConnectionSigned(w http.ResponseWriter, r *http.Request, provider ConnectionSigned, req *Request) {
	ctx := r.Context()
	providerID := provider.ID()
	if e.opts.ConnectionSecrets == nil {
		writeStatus(w, http.StatusServiceUnavailable, "this server cannot open connection secrets, so "+providerID+" deliveries cannot be verified")
		return
	}
	account, err := provider.SignedAccount(req)
	if err != nil {
		logging.WarnContext(r.Context(), "integration delivery names no account", "provider", providerID, "error", err)
		writeStatus(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	routes, err := e.opts.Store.ListIntegrationTriggers(ctx, providerID)
	if err != nil {
		logging.ErrorContext(r.Context(), "integration delivery could not be verified", "provider", providerID, "error", err)
		writeStatus(w, http.StatusServiceUnavailable, "could not verify the delivery; retry")
		return
	}

	type candidate struct{ userID, connectionID string }
	verdict := map[candidate]bool{}
	var verified []*core.IntegrationTriggerRoute
	for _, rt := range routes {
		t := rt.Trigger
		if t == nil || !t.Enabled || t.ConnectionID == nil || *t.ConnectionID == "" ||
			rt.ConnectionStatus != core.ConnectionStatusActive || rt.ConnectionAccount == "" || rt.ConnectionAccount != account {
			continue
		}
		c := candidate{userID: t.UserID, connectionID: *t.ConnectionID}
		ok, tried := verdict[c]
		if !tried {
			ok = e.verifyWithConnection(ctx, provider, req, c.userID, c.connectionID)
			verdict[c] = ok
		}
		if ok {
			verified = append(verified, rt)
		}
	}
	if len(verified) == 0 {
		logging.WarnContext(r.Context(), "integration delivery verified against no connection", "provider", providerID,
			"account", account, "candidates", len(verdict))
		writeStatus(w, http.StatusUnauthorized, "unauthorized")
		return
	}

	delivery, err := provider.Parse(ctx, req)
	if err != nil {
		logging.WarnContext(r.Context(), "integration delivery could not be parsed", "provider", providerID, "error", err)
		writeStatus(w, http.StatusBadRequest, "could not parse delivery")
		return
	}
	if delivery == nil {
		delivery = &Delivery{}
	}
	if delivery.Respond != nil {
		writeResponse(w, delivery.Respond)
		return
	}
	// The verified routes all record `account`; an event claiming another
	// account would be the provider's bug, and routeMatches drops it.
	e.recordAndAck(ctx, w, providerID, delivery, verified, req.ReceivedAt)
}

// A grants-mode (host-pinned, audited) connection is refused here by design:
// TokenSource.Token will not open it unaudited, and such connections never
// route inbound events, so a delivery that names one verifies against nothing.
func (e *EventsReceiver) verifyWithConnection(ctx context.Context, provider ConnectionSigned, req *Request, userID, connectionID string) bool {
	secret, err := e.opts.ConnectionSecrets.Token(ctx, userID, connectionID)
	if err != nil {
		logging.WarnContext(ctx, "connection secret could not be opened to verify a delivery", "provider", provider.ID(),
			"connection_id", connectionID, "error", err)
		return false
	}
	if err := provider.VerifyWith(req, secret); err != nil {
		if !errors.Is(err, ErrUnauthorized) {
			logging.WarnContext(ctx, "delivery verification failed", "provider", provider.ID(), "connection_id", connectionID, "error", err)
		}
		return false
	}
	return true
}

// routeAttempt carries the cutoff and lease check for replaying an inbox row.
type routeAttempt struct {
	receivedAt    time.Time
	beforeTrigger func(context.Context) error
	// moved reports whether the trigger's project has moved to another org
	// since the delivery was received (store.TriggerMovedSince).
	moved func(context.Context, *core.Trigger) (bool, error)
}

// route hands each event to every trigger it reaches.
//
// An event reaches a trigger only when the trigger's connection records the
// event's account — the store has already dropped triggers whose connection
// is not their own owner's — the connection is active, and the source config
// matches the event's type and attributes. A trigger that passes is handed to
// the intake, which records it (and applies the owner's CEL filter). One
// delivery reaching many triggers is many events, each deduped on its own.
//
// An event with a ResourceKey is access-gated instead: it reaches only the
// triggers whose owner holds a fresh access grant for its (account,
// resource), and the connection-account routes are not consulted for it —
// unless it is ConnectionScoped, when the trigger's own active connection
// must ALSO record the event's account (see AccessAndConnection).
//
// verified, when non-nil, REPLACES the integration's route list: the
// delivery was verified per connection, and only those connections' routes
// may hear it. It is never widened to the full list.
//
// The triggers are recorded one at a time, each in a step of its own
// (recordTimeout), and share one triggers.Batch for this routing attempt.
func (e *EventsReceiver) route(ctx context.Context, providerID string, events []Event, verified []*core.IntegrationTriggerRoute, attempt *routeAttempt) error {
	if len(events) == 0 {
		return nil
	}
	ctx, done := chatupdates.WithInboxBudget(ctx)
	defer done()
	var (
		routes       = verified
		routesLoaded = verified != nil
		batch        = triggers.NewBatch()
		errs         []error
	)
	// loadRoutes is the integration's full route list, read once per
	// routing attempt.
	var all []*core.IntegrationTriggerRoute
	var allLoaded bool
	loadRoutes := func() ([]*core.IntegrationTriggerRoute, error) {
		if allLoaded {
			return all, nil
		}
		stepCtx, cancelStep := e.step(ctx)
		defer cancelStep()
		var err error
		all, err = e.opts.Store.ListIntegrationTriggers(stepCtx, providerID)
		if err != nil {
			return nil, fmt.Errorf("list %s triggers: %w", providerID, err)
		}
		allLoaded = true
		return all, nil
	}
	for _, ev := range events {
		if ev.AccountKey == "" || ev.DeliveryID == "" || ev.Type == "" || ev.Sender == nil {
			logging.WarnContext(ctx, "integration event is missing its account, delivery id, type or sender; dropped",
				"provider", providerID, "type", ev.Type)
			continue
		}
		if ev.ResourceKey != "" {
			if verified != nil {
				// Access grants are not the connections that verified this
				// delivery; routing through them would skip that check.
				logging.WarnContext(ctx, "a per-connection-verified event carries a resource key; dropped",
					"provider", providerID, "type", ev.Type)
				continue
			}
			err := e.routeByAccess(ctx, batch, providerID, ev, loadRoutes, attempt)
			if errors.Is(err, errInboxLeaseLost) {
				return err
			}
			errs = append(errs, err)
			continue
		}
		if !routesLoaded {
			var err error
			if routes, err = loadRoutes(); err != nil {
				return err
			}
			routesLoaded = true
		}
		for _, r := range routes {
			if !routeMatches(r, ev) {
				continue
			}
			err := e.recordFor(ctx, batch, providerID, r.Trigger, ev, attempt)
			if errors.Is(err, errInboxLeaseLost) {
				return err
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// recordFor hands ev to trigger t in a step of its own, so a trigger that is
// slow to record (or fails) leaves the rest of the delivery its full budget.
// A trigger its org's policy refuses hears nothing and is not an error.
func (e *EventsReceiver) recordFor(ctx context.Context, batch *triggers.Batch, providerID string, t *core.Trigger, ev Event, attempt *routeAttempt) error {
	if attempt != nil && t.CreatedAt.After(attempt.receivedAt) {
		return nil
	}
	ctx, cancel := e.step(ctx)
	defer cancel()
	if attempt != nil {
		if err := attempt.beforeTrigger(ctx); err != nil {
			return err
		}
	}
	if ok, err := e.policyAdmits(ctx, providerID, t); !ok {
		return err
	}
	opts := triggers.AcceptOptions{Batch: batch}
	// What an org's installation delivered before the move was the org's the
	// project left, though the move turned the trigger on again since.
	if cfg, err := triggers.IntegrationConfigFor(t); attempt != nil && err == nil && cfg.Installation != "" {
		switch moved, err := attempt.moved(ctx, t); {
		case err != nil:
			return err
		case moved:
			opts.Skip = core.TriggerEventOrgMovedDetail
		}
	}
	if _, err := e.opts.Intake.Accept(ctx, t, toInbound(providerID, t, ev), opts); err != nil {
		return fmt.Errorf("trigger %s: %w", t.ID, err)
	}
	return nil
}

// scopeAccessEvents applies provider's AccessRouting to the events it
// parsed, before they are stored or routed: unless it declares AccessOnly,
// its access-gated events are marked ConnectionScoped, and an AccessRequired
// provider's events without a ResourceKey are dropped. An AccessOnly
// provider's events are returned untouched, so its stored deliveries keep
// their bytes.
func scopeAccessEvents(ctx context.Context, provider Provider, events []Event) []Event {
	routing := accessRoutingOf(provider)
	if routing == AccessOnly {
		return events
	}
	kept := events[:0]
	for _, ev := range events {
		switch {
		case ev.ResourceKey != "":
			ev.ConnectionScoped = true
		case routing == AccessRequired:
			logging.WarnContext(ctx, "an access-required provider reported an event with no resource; dropped",
				"provider", provider.ID(), "type", ev.Type)
			continue
		}
		kept = append(kept, ev)
	}
	return kept
}

// routeByAccess hands an access-gated event to every trigger whose owner can
// see its resource and, for a ConnectionScoped event, whose own active
// connection records the event's account. The decision is made before any
// row is written, so the event never appears in the history of a user who
// cannot see it, nor on a trigger bound to another account.
func (e *EventsReceiver) routeByAccess(ctx context.Context, batch *triggers.Batch, providerID string, ev Event, routes func() ([]*core.IntegrationTriggerRoute, error), attempt *routeAttempt) error {
	stepCtx, cancelStep := e.step(ctx)
	matched, err := e.opts.Store.ListAccessRoutedTriggers(stepCtx, providerID, ev.AccountKey, ev.ResourceKey, e.now().Add(-AccessFreshness))
	cancelStep()
	if err != nil {
		return fmt.Errorf("list %s triggers for %s/%s: %w", providerID, ev.AccountKey, ev.ResourceKey, err)
	}
	if ev.ConnectionScoped && len(matched) != 0 {
		all, err := routes()
		if err != nil {
			return err
		}
		matched = onOwnConnectionTo(matched, all, ev.AccountKey)
	}
	var errs []error
	for _, t := range matched {
		cfg, err := triggers.IntegrationConfigFor(t)
		if err != nil || !t.Enabled || !eventInScope(t, cfg, ev) {
			continue
		}
		err = e.recordFor(ctx, batch, providerID, t, ev, attempt)
		if errors.Is(err, errInboxLeaseLost) {
			return err
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// onOwnConnectionTo keeps the triggers of matched that hold an active
// connection recording account, per routes (ListIntegrationTriggers, which
// already drops a connection that is not the trigger's own owner's or its
// org's). A trigger with no connection, or one to another account, is
// dropped: a person who can see a team in two workspaces still hears each
// workspace only on the trigger connected to it.
func onOwnConnectionTo(matched []*core.Trigger, routes []*core.IntegrationTriggerRoute, account string) []*core.Trigger {
	if account == "" {
		return nil
	}
	bound := make(map[string]bool, len(routes))
	for _, r := range routes {
		if r.Trigger == nil || r.Trigger.ConnectionID == nil || *r.Trigger.ConnectionID == "" {
			continue
		}
		if r.ConnectionStatus == core.ConnectionStatusActive && r.ConnectionAccount == account {
			bound[r.Trigger.ID] = true
		}
	}
	kept := matched[:0:0]
	for _, t := range matched {
		if bound[t.ID] {
			kept = append(kept, t)
		}
	}
	return kept
}

// policyAdmits applies t's org's integrations policy before an event reaches
// t (org-policies §4.3, §5): a trigger whose integration the policy refuses
// hears nothing, and is paused once (AutoPause.IntegrationRefused). The error
// is a policy that cannot be read where the point enforces: the delivery is
// answered 503 and the sender retries, the recorded half deduping. A pause
// that could not be written still drops the event; the next one pauses it.
func (e *EventsReceiver) policyAdmits(ctx context.Context, providerID string, t *core.Trigger) (bool, error) {
	refused, err := e.opts.AutoPause.IntegrationRefused(ctx, t, providerID)
	if refused {
		if err != nil {
			logging.WarnContext(ctx, "could not pause a trigger its organization's policy refuses; its event is dropped",
				"provider", providerID, "trigger_id", t.ID, "error", err)
		}
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("trigger %s: %w", t.ID, err)
	}
	return true, nil
}

// revoke applies a delivery's access revocations. An unscoped one (no account
// and no subject) would delete every user's access, so it is dropped loudly.
func (e *EventsReceiver) revoke(ctx context.Context, providerID string, revs []core.IntegrationAccessRevocation) error {
	var errs []error
	for _, rev := range revs {
		if rev.AccountKey == "" && rev.SubjectID == "" {
			logging.WarnContext(ctx, "integration access revocation names no account or subject; ignored", "provider", providerID)
			continue
		}
		n, err := e.opts.Store.RevokeIntegrationAccess(ctx, providerID, rev)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		logging.InfoContext(ctx, "integration access revoked", "provider", providerID,
			"account", rev.AccountKey, "resource", rev.ResourceKey, "subject", rev.SubjectID, "grants", n)
	}
	return errors.Join(errs...)
}

func routeMatches(r *core.IntegrationTriggerRoute, ev Event) bool {
	if r.Trigger == nil || !r.Trigger.Enabled || r.ConnectionStatus != core.ConnectionStatusActive {
		return false
	}
	// An account-less connection covers nothing: matching "" to "" would
	// route every event of the provider to it.
	if r.ConnectionAccount == "" || r.ConnectionAccount != ev.AccountKey {
		return false
	}
	cfg, err := triggers.IntegrationConfigFor(r.Trigger)
	if err != nil {
		return false
	}
	return eventInScope(r.Trigger, cfg, ev)
}

// eventInScope is IntegrationEventMatches, noting at debug level an event the
// trigger's typed scope dropped. Nothing else records it: a row per
// out-of-scope event per activation is the noise the scope exists to remove.
func eventInScope(t *core.Trigger, cfg core.IntegrationConfig, ev Event) bool {
	if triggers.IntegrationEventMatches(cfg, ev.Type, ev.Attributes) {
		return true
	}
	if attr := triggers.IntegrationScopeMiss(cfg, ev.Type, ev.Attributes); attr != "" {
		logging.Debug("integration event is outside the trigger's scope; dropped",
			"trigger_id", t.ID, "event", ev.Type, "attribute", attr)
	}
	return false
}

func toInbound(providerID string, trigger *core.Trigger, ev Event) triggers.InboundEvent {
	attrs := make(map[string]any, len(ev.Attributes))
	for k, v := range ev.Attributes {
		attrs[k] = v
	}
	return triggers.InboundEvent{
		Kind:       core.TriggerEventKindIntegration,
		DedupeKey:  trigger.ID + ":" + ev.DeliveryID,
		OccurredAt: ev.OccurredAt,
		Payload:    inboundPayload(providerID, ev, attrs),
		Sender:     ev.Sender,
		Echo:       ev.Echo,
	}
}

// inboundPayload is trigger.payload for an integration event. Its shape is
// manifest.TriggerPayloadSchema's envelope; keep the two in step.
func inboundPayload(providerID string, ev Event, attrs map[string]any) map[string]any {
	payload := map[string]any{
		"integration": providerID,
		"event":       ev.Type,
		"account":     ev.AccountKey,
		"delivery_id": ev.DeliveryID,
		"attributes":  attrs,
		"data":        ev.Data,
	}
	if ev.ResourceKey != "" {
		payload["resource"] = ev.ResourceKey
	}
	return payload
}

func writeResponse(w http.ResponseWriter, resp *Response) {
	status := resp.Status
	if status == 0 {
		status = http.StatusOK
	}
	contentType := resp.ContentType
	if contentType == "" {
		contentType = "text/plain; charset=utf-8"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(resp.Body)
}
