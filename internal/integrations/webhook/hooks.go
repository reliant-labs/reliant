// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"context"
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // G505: HMAC-SHA1 is a sender's opt-in signing scheme; HMAC does not rely on SHA-1 collision resistance
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/vault"
)

// HooksStore is what the generic receiver reads. Stores satisfies it.
type HooksStore interface {
	GetTrigger(ctx context.Context, id string) (*core.Trigger, error)
	GetTriggerWebhookCredentials(ctx context.Context, id string) (*core.TriggerWebhookCredentials, error)
}

// SecretOpener opens a webhook trigger's sealed HMAC secret. Satisfied by
// vault.Service.
type SecretOpener interface {
	Open(ctx context.Context, tenant vault.Tenant, ciphertext, aad []byte) ([]byte, error)
}

// HooksOptions configures the generic receiver.
type HooksOptions struct {
	Store  HooksStore
	Intake Intake
	Inbox  ReceiptStore
	// Opener opens HMAC secrets; nil disables signature verification (a
	// trigger configured for it then accepts only its token).
	Opener SecretOpener
}

// HooksReceiver serves a webhook trigger's own URL:
//
//	POST /hooks/{trigger_id}/{token}   token in the path (Zapier and friends)
//	POST /hooks/{trigger_id}           Authorization: Bearer <token>, or an
//	                                   HMAC signature when configured
//
// Any one credential is enough. Every refusal — unknown trigger, wrong kind,
// wrong token, bad signature — is the same 404, so the endpoint does not
// reveal which trigger ids exist. A trigger that could not be read is a 503:
// a sender takes a 404 for good and does not retry it.
type HooksReceiver struct {
	opts HooksOptions
	now  func() time.Time
}

// NewHooksReceiver builds the generic receiver.
func NewHooksReceiver(opts HooksOptions) *HooksReceiver {
	return &HooksReceiver{opts: opts, now: time.Now}
}

// Register mounts the routes on a ServeMux-compatible registrar.
func (h *HooksReceiver) Register(handle func(pattern string, handler http.Handler)) {
	handle("/hooks/{trigger_id}", http.HandlerFunc(h.serve))
	handle("/hooks/{trigger_id}/{token}", http.HandlerFunc(h.serve))
}

// idempotencyHeaders name a sender-supplied event id, in preference order.
//
// X-Request-Id is not one of them, though it once was. It names a request,
// not an event: proxies set it on the way in (Envoy, in front of the hosted
// service, replaces whatever the sender sent with a fresh id), so it was a
// new key on every delivery, a sender's retry included, and the body-hash
// fallback below never applied. A sender that names its events uses one of
// these, or the trigger declares dedupe_key.
var idempotencyHeaders = []string{"Idempotency-Key", "X-Idempotency-Key", "X-Delivery-Id"}

// maxIdempotencyKey bounds a sender's key; a longer one is hashed.
const maxIdempotencyKey = 200

// bodyBucket is the window in which the same body without a key is treated
// as a retry of itself.
const bodyBucket = time.Minute

func (h *HooksReceiver) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeStatus(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx := r.Context()
	triggerID := r.PathValue("trigger_id")

	body, err := readBody(r)
	if err != nil {
		if errors.Is(err, errBodyTooLarge) {
			writeStatus(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("body exceeds %d bytes", MaxBodyBytes))
			return
		}
		writeStatus(w, http.StatusBadRequest, "could not read body")
		return
	}

	trigger, cfg, ok, err := h.authenticate(ctx, triggerID, r, body)
	if err != nil {
		logging.WarnContext(ctx, "webhook delivery could not be checked", "trigger_id", triggerID, "error", err)
		writeStatus(w, http.StatusServiceUnavailable, "could not check the delivery; retry")
		return
	}
	if !ok {
		writeStatus(w, http.StatusNotFound, "not found")
		return
	}
	h.receive(w, r, trigger, cfg, body)
}

// deliverTo records a delivery for a webhook trigger the caller was already
// authorized to reach by something other than the trigger's own credential:
// control-plane, through the deployment's allowlist
// (controlplaneroutes.NewTriggerDeliverHandler). Past that it is an ordinary
// delivery (receive). A trigger that is missing, or is not a webhook, is a
// 404; one that could not be read is a 503.
func (h *HooksReceiver) deliverTo(w http.ResponseWriter, r *http.Request, triggerID string, body []byte) {
	ctx := r.Context()
	trigger, err := h.opts.Store.GetTrigger(ctx, triggerID)
	if err != nil && !errors.Is(err, core.ErrTriggerNotFound) {
		logging.WarnContext(ctx, "internal trigger delivery could not be checked", "trigger_id", triggerID, "error", err)
		writeStatus(w, http.StatusServiceUnavailable, "could not check the delivery; retry")
		return
	}
	if err != nil || trigger == nil || trigger.Kind != core.TriggerKindWebhook {
		writeStatus(w, http.StatusNotFound, "not found")
		return
	}
	cfg, err := triggers.WebhookConfigFor(trigger)
	if err != nil {
		logging.WarnContext(ctx, "webhook trigger config does not parse", "trigger_id", triggerID, "error", err)
		writeStatus(w, http.StatusNotFound, "not found")
		return
	}
	h.receive(w, r, trigger, cfg, body)
}

// receive records an authorized delivery for trigger and answers the sender.
func (h *HooksReceiver) receive(w http.ResponseWriter, r *http.Request, trigger *core.Trigger, cfg core.WebhookConfig, body []byte) {
	ctx := r.Context()
	if !trigger.Enabled {
		// Authorized, so the sender may know: it is a real answer, and a
		// retrying sender should stop rather than hammer.
		writeStatus(w, http.StatusConflict, "trigger is disabled")
		return
	}

	now := h.now().UTC()
	sigHeader := ""
	if cfg.HMAC != nil {
		sigHeader = hmacHeader(cfg.HMAC)
	}
	payload := map[string]any{
		"body":         parseBody(body, r.Header),
		"headers":      recordedHeaders(r.Header, sigHeader),
		"query":        recordedQuery(r.URL.Query()),
		"content_type": r.Header.Get("Content-Type"),
		"received_at":  now.Format(time.RFC3339),
	}
	recCtx, cancel := recordingContext(ctx)
	defer cancel()
	ev := triggers.InboundEvent{
		Kind:       core.TriggerEventKindWebhook,
		DedupeKey:  trigger.ID + ":" + deliveryKey(r.Header, body, now),
		OccurredAt: now,
		Payload:    payload,
		Sender:     webhookSender(trigger),
	}
	if h.opts.Inbox != nil {
		h.receiveHook(recCtx, w, r, trigger, ev, now)
		return
	}
	res, err := h.opts.Intake.Accept(recCtx, trigger, ev, triggers.AcceptOptions{})
	if err != nil {
		logging.ErrorContext(r.Context(), "webhook delivery could not be recorded", "trigger_id", trigger.ID, "error", err)
		writeStatus(w, http.StatusServiceUnavailable, "could not record the delivery; retry")
		return
	}
	writeHookAccepted(w, res)
}

func writeHookAccepted(w http.ResponseWriter, res *triggers.AcceptResult) {
	writeHookJSON(w, map[string]any{"event_id": res.EventID, "outcome": res.Outcome, "duplicate": res.Duplicate})
}

func writeHookJSON(w http.ResponseWriter, body map[string]any) {
	reply, err := json.Marshal(body)
	if err != nil {
		writeStatus(w, http.StatusAccepted, "accepted")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write(append(reply, '\n'))
}

// webhookSender is a generic webhook's trigger.sender. A webhook names no
// person: what is known is that the caller held this trigger's credential
// (its token, or its HMAC secret) or is control-plane delivering a source the
// deployment binds to this trigger (deliverTo), so the sender is the trigger
// itself and verified means exactly that. It has already been checked.
func webhookSender(trigger *core.Trigger) *core.TriggerSender {
	return &core.TriggerSender{Kind: core.TriggerSenderKindWebhook, ID: trigger.ID, DisplayName: trigger.Name, Verified: true}
}

// authenticate resolves the trigger and checks the request carries one of
// its credentials. An error means the trigger could not be read, so neither is
// known.
func (h *HooksReceiver) authenticate(ctx context.Context, triggerID string, r *http.Request, body []byte) (*core.Trigger, core.WebhookConfig, bool, error) {
	var cfg core.WebhookConfig
	// Postgres refuses text that is not UTF-8 or holds a NUL, which would read
	// as a failure: no trigger has such an id.
	if triggerID == "" || !utf8.ValidString(triggerID) || strings.ContainsRune(triggerID, 0) {
		return nil, cfg, false, nil
	}
	trigger, err := h.opts.Store.GetTrigger(ctx, triggerID)
	if err != nil && !errors.Is(err, core.ErrTriggerNotFound) {
		return nil, cfg, false, err
	}
	if err != nil || trigger == nil || trigger.Kind != core.TriggerKindWebhook {
		return nil, cfg, false, nil
	}
	cfg, err = triggers.WebhookConfigFor(trigger)
	if err != nil {
		logging.WarnContext(ctx, "webhook trigger config does not parse", "trigger_id", triggerID, "error", err)
		return nil, cfg, false, nil
	}
	creds, err := h.opts.Store.GetTriggerWebhookCredentials(ctx, triggerID)
	if err != nil && !errors.Is(err, core.ErrTriggerNotFound) {
		return nil, cfg, false, err
	}
	if err != nil || creds == nil {
		return nil, cfg, false, nil
	}

	// A pending token is one handed to its sender whose promotion has not
	// been stored yet (an alerting receiver's, triggers.Alerting.Provision):
	// the sender holds it, so it opens the trigger too. So does the one it held
	// before, until the sender has taken up the new one, but only while Reliant
	// still connects the trigger to that sender.
	tokenMatches := func(token string) bool {
		if triggers.WebhookTokenMatches(creds.TokenHash, token) || triggers.WebhookTokenMatches(creds.PendingTokenHash, token) {
			return true
		}
		return trigger.Enabled && triggers.IsAlertingWebhook(trigger) &&
			creds.PreviousTokenUntil != nil && h.now().Before(*creds.PreviousTokenUntil) &&
			triggers.WebhookTokenMatches(creds.PreviousTokenHash, token)
	}
	if token := r.PathValue("token"); token != "" {
		return trigger, cfg, tokenMatches(token), nil
	}
	if token, ok := bearerToken(r.Header); ok {
		return trigger, cfg, tokenMatches(token), nil
	}
	if cfg.HMAC != nil && len(creds.SecretSealed) > 0 && h.opts.Opener != nil {
		secret, err := h.opts.Opener.Open(ctx, vault.UserTenant(trigger.UserID), creds.SecretSealed, triggers.WebhookSecretAAD(trigger.ID))
		if err != nil {
			logging.ErrorContext(ctx, "webhook trigger secret does not open", "trigger_id", triggerID, "error", err)
			return nil, cfg, false, nil
		}
		defer clear(secret)
		return trigger, cfg, VerifyHMAC(cfg.HMAC, secret, body, r.Header.Get(hmacHeader(cfg.HMAC))), nil
	}
	return nil, cfg, false, nil
}

func bearerToken(header http.Header) (string, bool) {
	auth := header.Get("Authorization")
	scheme, token, ok := strings.Cut(auth, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != ""
}

func hmacHeader(cfg *core.WebhookHMACConfig) string {
	if cfg.Header == "" {
		return "X-Signature-256"
	}
	return cfg.Header
}

// VerifyHMAC checks a signature header value against an HMAC of body under
// secret, in constant time. Exported for providers whose signature is a plain
// body HMAC.
func VerifyHMAC(cfg *core.WebhookHMACConfig, secret, body []byte, signature string) bool {
	if len(secret) == 0 || signature == "" {
		return false
	}
	if cfg.Prefix != "" {
		if !strings.HasPrefix(signature, cfg.Prefix) {
			return false
		}
		signature = strings.TrimPrefix(signature, cfg.Prefix)
	}
	var newHash func() hash.Hash
	switch cfg.Algorithm {
	case "", "sha256":
		newHash = sha256.New
	case "sha1":
		newHash = sha1.New
	case "sha512":
		newHash = sha512.New
	default:
		return false
	}
	var got []byte
	var err error
	if cfg.Encoding == "base64" {
		got, err = base64.StdEncoding.DecodeString(signature)
	} else {
		got, err = hex.DecodeString(strings.ToLower(signature))
	}
	if err != nil {
		return false
	}
	mac := hmac.New(newHash, secret)
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// deliveryKey is the delivery's dedupe key within its trigger: the sender's
// idempotency key when it gives one, else the body's hash within a
// one-minute bucket — so a sender retrying the same body is one event, and
// the same body sent again later is another.
//
// It is the DEFAULT. A trigger whose declaration sets dedupe_key has the
// intake replace it with a key rendered from the payload
// (triggers.Intake.declaredDedupeKey), for senders such as Alertmanager that
// send no idempotency header and repeat the same event with a changed body.
func deliveryKey(header http.Header, body []byte, now time.Time) string {
	if key := explicitDeliveryKey(header); key != "" {
		return key
	}
	sum := sha256.Sum256(body)
	return fmt.Sprintf("body:%s:%d", hex.EncodeToString(sum[:16]), now.Truncate(bodyBucket).Unix())
}

func explicitDeliveryKey(header http.Header) string {
	for _, name := range idempotencyHeaders {
		if key := strings.TrimSpace(header.Get(name)); key != "" {
			if len(key) > maxIdempotencyKey {
				sum := sha256.Sum256([]byte(key))
				key = hex.EncodeToString(sum[:])
			}
			return "key:" + key
		}
	}
	return ""
}
