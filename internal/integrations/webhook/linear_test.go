// Copyright (c) 2025 Reliant Labs
package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/webhook/linear"
	"github.com/reliant-labs/reliant/internal/observability"
)

const (
	linearSecret = "linear-webhook-secret-test"
	linearOrg    = "11111111-1111-4111-8111-111111111111"
	linearEng    = "22222222-2222-4222-8222-222222222222"
)

// linearSent is the fixtures' webhookTimestamp.
var linearSent = time.UnixMilli(1766476800000).UTC()

func linearFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("linear", "testdata", name+".json"))
	require.NoError(t, err)
	return b
}

func signLinear(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func linearRequest(body []byte, sig string, at time.Time) *Request {
	h := http.Header{}
	if sig != "" {
		h.Set(linear.SignatureHeader, sig)
	}
	h.Set(linear.DeliveryHeader, "delivery-1")
	return &Request{Method: http.MethodPost, Header: h, Body: body, ReceivedAt: at}
}

func TestLinearVerify(t *testing.T) {
	p := NewLinearProvider(linearSecret)
	body := linearFixture(t, "Issue.create")
	good := signLinear(linearSecret, body)
	changed := append([]byte(nil), body...)
	changed[len(changed)-3] ^= 1
	stale := func() float64 {
		return testutil.ToFloat64(observability.TriggerDeliveryRejections.WithLabelValues("linear", "stale"))
	}

	cases := []struct {
		name string
		req  *Request
		ok   bool
	}{
		{"good", linearRequest(body, good, linearSent.Add(time.Second)), true},
		{"4 minutes old", linearRequest(body, good, linearSent.Add(4*time.Minute)), true},
		{"4 minutes ahead", linearRequest(body, good, linearSent.Add(-4*time.Minute)), true},
		{"wrong secret", linearRequest(body, signLinear("another-secret", body), linearSent), false},
		{"missing signature", linearRequest(body, "", linearSent), false},
		{"malformed signature", linearRequest(body, "zz"+good[2:], linearSent), false},
		{"short signature", linearRequest(body, good[:32], linearSent), false},
		{"body changed by one byte", linearRequest(changed, good, linearSent), false},
		{"6 minutes old", linearRequest(body, good, linearSent.Add(6*time.Minute)), false},
		{"6 minutes ahead", linearRequest(body, good, linearSent.Add(-6*time.Minute)), false},
	}
	for _, tc := range cases {
		err := p.Verify(t.Context(), tc.req)
		if tc.ok {
			assert.NoError(t, err, tc.name)
		} else {
			assert.ErrorIs(t, err, ErrUnauthorized, tc.name)
		}
	}

	// The window is on the SIGNED webhookTimestamp: a fresh Linear-Timestamp
	// header does not rescue a stale body, and a body without one is refused.
	before := stale()
	req := linearRequest(body, good, linearSent.Add(time.Hour))
	req.Header.Set("Linear-Timestamp", "1766480400000")
	assert.ErrorIs(t, p.Verify(t.Context(), req), ErrUnauthorized)
	assert.Equal(t, before+1, stale(), "a refusal for age is counted")

	noTS := []byte(strings.Replace(string(body), `"webhookTimestamp": 1766476800000,`, "", 1))
	require.NotEqual(t, body, noTS)
	req = linearRequest(noTS, signLinear(linearSecret, noTS), linearSent)
	req.Header.Set("Linear-Timestamp", "1766476800000")
	assert.ErrorIs(t, p.Verify(t.Context(), req), ErrUnauthorized, "missing webhookTimestamp")

	assert.Error(t, NewLinearProvider("").Verify(t.Context(), linearRequest(body, good, linearSent)))
}

// linearEnv is the app-level receiver with the shipped Linear provider,
// registered from its secret, over the fake store.
func linearEnv(t *testing.T) *eventsEnv {
	t.Helper()
	store := newFakeStore()
	intake := &fakeIntake{}
	registry, err := RegistryFor(RegistryConfig{LinearWebhookSecret: linearSecret})
	require.NoError(t, err)
	receiver := NewEventsReceiver(EventsOptions{Store: store, Intake: intake, Registry: registry, PublicURL: "https://api.example.com"})
	receiver.now = func() time.Time { return linearSent.Add(2 * time.Second) }
	mux := http.NewServeMux()
	receiver.Register(func(pattern string, h http.Handler) { mux.Handle(pattern, h) })
	return &eventsEnv{store: store, intake: intake, registry: registry, receiver: receiver, handler: mux}
}

func (e *eventsEnv) postLinear(t *testing.T, body []byte, sig, delivery string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://internal:8080/integrations/linear/events", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	if sig != "" {
		req.Header.Set(linear.SignatureHeader, sig)
	}
	if delivery != "" {
		req.Header.Set(linear.DeliveryHeader, delivery)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func linearRouteTrigger(t *testing.T, id, user, connection string, events ...string) *core.Trigger {
	t.Helper()
	raw, err := json.Marshal(core.IntegrationConfig{Integration: "linear", Events: events})
	require.NoError(t, err)
	return &core.Trigger{ID: id, UserID: user, Kind: core.TriggerKindIntegration, Enabled: true, Config: raw, ConnectionID: &connection}
}

func (e *eventsEnv) bindLinear(tr *core.Trigger, account string) {
	e.store.routes["linear"] = append(e.store.routes["linear"], &core.IntegrationTriggerRoute{
		Trigger: tr, ConnectionAccount: account, ConnectionStatus: core.ConnectionStatusActive,
	})
}

// A signed delivery is answered exactly 200 and reaches the trigger whose
// owner can see the team and whose connection is to the workspace; the same
// body under a new Linear-Delivery (a replay with a changed, unsigned
// header) records nothing more; a bad signature is 401 and records nothing.
func TestLinearDeliveriesThroughTheReceiver(t *testing.T) {
	env := linearEnv(t)
	alice := linearRouteTrigger(t, "alice-created", "alice", "conn-alice", "issue.created")
	env.bindLinear(alice, linearOrg)
	env.store.grantAccess("alice", linearOrg, linearEng, "")

	body := linearFixture(t, "Issue.create")
	assert.Equal(t, http.StatusUnauthorized, env.postLinear(t, body, signLinear("wrong", body), "d-1").Code)
	assert.Equal(t, http.StatusUnauthorized, env.postLinear(t, body, "", "d-1").Code)
	assert.Empty(t, env.intake.all(), "a refused delivery records nothing")

	rec := env.postLinear(t, body, signLinear(linearSecret, body), "d-1")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.Equal(t, []string{"alice-created"}, env.intake.triggerIDs())
	got := env.intake.all()[0].Event
	assert.Equal(t, "issue.created", got.Payload["event"])
	assert.Equal(t, linearOrg, got.Payload["account"])
	assert.Equal(t, linearEng, got.Payload["resource"])
	assert.Equal(t, core.TriggerSenderKindLinear, got.Sender.Kind)

	for _, delivery := range []string{"d-1", "d-2-replayed"} {
		rec = env.postLinear(t, body, signLinear(linearSecret, body), delivery)
		require.Equal(t, http.StatusOK, rec.Code)
	}
	accepted := 0
	for _, a := range env.intake.all() {
		if a.TriggerID == "alice-created" {
			accepted++
		}
	}
	assert.Equal(t, 1, accepted, "a duplicate or a replay under a new header fires nothing new")

	// A signed delivery without Linear-Delivery is refused.
	assert.Equal(t, http.StatusBadRequest, env.postLinear(t, body, signLinear(linearSecret, body), "").Code)
}

func TestLinearUnknownTypeIsAckedWithNothing(t *testing.T) {
	env := linearEnv(t)
	env.bindLinear(linearRouteTrigger(t, "all", "alice", "conn", "*"), linearOrg)
	env.store.grantAccess("alice", linearOrg, linearEng, "")
	for _, name := range []string{"Project.create", "Issue.remove", "Comment.create.document"} {
		body := linearFixture(t, name)
		rec := env.postLinear(t, body, signLinear(linearSecret, body), "d-"+name)
		assert.Equal(t, http.StatusOK, rec.Code, name)
	}
	assert.Empty(t, env.intake.all())
	assert.Empty(t, env.store.revocations)
}

func TestLinearUninstallRevokesTheWorkspace(t *testing.T) {
	env := linearEnv(t)
	body := linearFixture(t, "OAuthApp.revoked")
	rec := env.postLinear(t, body, signLinear(linearSecret, body), "d-revoke")
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []core.IntegrationAccessRevocation{{AccountKey: linearOrg}}, env.store.revocations)
}

// Without the secret Linear is not received: the route is 404, the
// integration has no inbound source (so its triggers are refused), and its
// triggers need a connection when it is.
func TestLinearIsRegisteredOnlyWithItsSecret(t *testing.T) {
	r, err := RegistryFor(RegistryConfig{})
	require.NoError(t, err)
	assert.False(t, r.HasInboundSource("linear"))
	_, ok := r.Provider("linear")
	assert.False(t, ok)

	r, err = RegistryFor(RegistryConfig{LinearWebhookSecret: "  " + linearSecret + " "})
	require.NoError(t, err)
	assert.True(t, r.HasInboundSource("linear"))
	assert.True(t, r.TriggerConnectionRequired("linear"))
	p, ok := r.Provider("linear")
	require.True(t, ok)
	assert.Equal(t, AccessRequired, accessRoutingOf(p))
}
