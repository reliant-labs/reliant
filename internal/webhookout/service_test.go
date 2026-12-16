// Copyright (c) 2025 Reliant Labs
package webhookout_test

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/vault"
	"github.com/reliant-labs/reliant/internal/webhookout"
	"github.com/reliant-labs/reliant/internal/webhookout/delivery"
)

// roles is a membership: user -> org -> role.
type roles map[string]map[string]string

func (r roles) IsMember(_ context.Context, user, org string) (bool, bool, error) {
	_, ok := r[user][org]
	return ok, true, nil
}

func (r roles) RoleFresh(_ context.Context, user, org string) (string, bool, error) {
	return r[user][org], true, nil
}

// sealer binds each "ciphertext" to its tenant and aad, so a test can check
// what a secret was sealed under.
type sealer struct{}

func (sealer) Seal(_ context.Context, t vault.Tenant, plaintext, aad []byte) ([]byte, error) {
	return []byte(t.Kind + "/" + t.ID + "|" + string(aad) + "|" + string(plaintext)), nil
}

type starts struct {
	mu   sync.Mutex
	ids  []string
	busy bool
	down bool
}

func (s *starts) StartDelivery(_ context.Context, id string, redeliver bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !redeliver {
		panic("the management service only redelivers")
	}
	if s.busy {
		return delivery.ErrDeliveryInFlight
	}
	if s.down {
		return errors.New("temporal is unavailable")
	}
	s.ids = append(s.ids, id)
	return nil
}

type fixture struct {
	env    *storetest.Env
	svc    webhookout.Service
	starts *starts
	sa     *bool
}

var members = roles{
	"admin-a":  {"org-a": "admin"},
	"member-a": {"org-a": "member"},
	"svc-a":    {"org-a": "member"},
	"admin-b":  {"org-b": "owner"},
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	env := storetest.New(t)
	f := &fixture{env: env, starts: &starts{}, sa: new(bool)}
	svc, err := webhookout.New(webhookout.Deps{
		Endpoints:  store.NewWebhookEndpointExtStore(env.ORM),
		Secrets:    store.NewWebhookEndpointSecretExtStore(env.ORM),
		Deliveries: store.NewWebhookDeliveryExtStore(env.ORM),
		Attempts:   store.NewWebhookDeliveryAttemptExtStore(env.ORM),
		Vault:      sealer{},
		Starter:    f.starts,
		URLs: netguard.Policy{LookupIP: func(context.Context, string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		}},
		Principals: principals{f.sa},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.svc = svc
	return f
}

type principals struct{ sa *bool }

func (p principals) IsServiceAccount(context.Context) bool { return *p.sa }

// person is ctx for a person signed in to the app.
func person() context.Context {
	ctx := authz.WithMembership(context.Background(), members)
	return auth.WithCredential(ctx, auth.CredentialSession)
}

// software is ctx for a credential an agent or a script holds.
func software() context.Context {
	ctx := authz.WithMembership(context.Background(), members)
	return auth.WithCredential(ctx, auth.CredentialAccessToken)
}

var (
	adminA  = webhookout.Caller{UserID: "admin-a", OrgID: "org-a"}
	memberA = webhookout.Caller{UserID: "member-a", OrgID: "org-a"}
	svcA    = webhookout.Caller{UserID: "svc-a", OrgID: "org-a"}
	adminB  = webhookout.Caller{UserID: "admin-b", OrgID: "org-b"}
	// intruder names org A while a member of org B only.
	intruder = webhookout.Caller{UserID: "admin-b", OrgID: "org-a"}
)

func (f *fixture) create(t *testing.T, ctx context.Context, c webhookout.Caller) (*core.WebhookEndpoint, string) {
	t.Helper()
	ep, secret, err := f.svc.CreateEndpoint(ctx, c, webhookout.EndpointInput{
		URL: "https://hooks.example.com/reliant", EventTypes: []core.RunLogEventType{core.RunLogRunCompleted, core.RunLogRunCompleted, core.RunLogRunFailed},
	})
	if err != nil {
		t.Fatalf("CreateEndpoint: %v", err)
	}
	return ep, secret
}

func wantCode(t *testing.T, what string, err error, code connect.Code) {
	t.Helper()
	if err == nil || svcerr.Code(err) != code {
		t.Fatalf("%s = %v, want %s", what, err, code)
	}
}

func TestCreateEndpoint_SealsTheSecretUnderTheOrgAndShowsItOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ep, secret := f.create(t, person(), adminA)
	if !strings.HasPrefix(secret, "whsec_") || ep.OrgID != "org-a" || !ep.Enabled ||
		len(ep.EventTypes) != 2 || !strings.HasPrefix(ep.ID, "whe_") {
		t.Fatalf("created %+v with secret %q", ep, secret)
	}
	secrets, err := store.ListActiveWebhookEndpointSecrets(context.Background(), f.env.ORM, ep.ID, time.Now())
	if err != nil || len(secrets) != 1 {
		t.Fatalf("secrets = %v, %v", secrets, err)
	}
	wantSealed := "org/org-a|" + string(delivery.SecretAAD(ep.ID, secrets[0].ID)) + "|" + secret
	if string(secrets[0].SecretSealed) != wantSealed {
		t.Fatalf("sealed = %q, want it sealed under the org with the endpoint's aad", secrets[0].SecretSealed)
	}
	listed, err := f.svc.ListEndpoints(person(), adminA)
	if err != nil || len(listed) != 1 || listed[0].ID != ep.ID {
		t.Fatalf("ListEndpoints = %v, %v", listed, err)
	}
}

func TestCreateEndpoint_ValidatesTheURLAndFilter(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tc := range []struct{ name, url string }{
		{"plain http", "http://hooks.example.com/"},
		{"relative", "/hooks"},
		{"credentials", "https://user:pw@hooks.example.com/"},
		{"loopback", "https://127.0.0.1/hooks"},
		{"localhost", "https://localhost/hooks"},
		{"metadata", "https://169.254.169.254/latest/meta-data"},
		{"private", "https://10.0.0.5/hooks"},
	} {
		_, _, err := f.svc.CreateEndpoint(person(), adminA, webhookout.EndpointInput{URL: tc.url})
		wantCode(t, tc.name, err, connect.CodeInvalidArgument)
	}
	_, _, err := f.svc.CreateEndpoint(person(), adminA, webhookout.EndpointInput{URL: "https://hooks.example.com/", EventTypes: []core.RunLogEventType{"run.exploded"}})
	wantCode(t, "an unknown event type", err, connect.CodeInvalidArgument)
}

// Only an org's owners and admins acting as people, or its service account,
// manage its endpoints; a plain member, an admin's CLI login and a non-member
// are refused.
func TestAuthorization(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	in := webhookout.EndpointInput{URL: "https://hooks.example.com/"}

	_, _, err := f.svc.CreateEndpoint(person(), memberA, in)
	wantCode(t, "a plain member", err, connect.CodePermissionDenied)
	_, _, err = f.svc.CreateEndpoint(software(), adminA, in)
	wantCode(t, "an admin's software credential", err, connect.CodePermissionDenied)
	_, _, err = f.svc.CreateEndpoint(person(), intruder, in)
	wantCode(t, "a non-member", err, connect.CodePermissionDenied)
	_, err = f.svc.ListEndpoints(person(), webhookout.Caller{UserID: "admin-a"})
	wantCode(t, "no org", err, connect.CodePermissionDenied)

	*f.sa = true
	if _, _, err := f.svc.CreateEndpoint(software(), svcA, in); err != nil {
		t.Fatalf("the org's service account was refused: %v", err)
	}
	_, _, err = f.svc.CreateEndpoint(software(), intruder, in)
	wantCode(t, "a service account naming another org", err, connect.CodePermissionDenied)
}

// No caller reaches another org's endpoint or delivery: each is NotFound, as
// if it did not exist, and lists show only the caller's org.
func TestOrgIsolation(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := person()
	ep, _ := f.create(t, ctx, adminA)
	d := seedDelivery(t, f, ep, "run-1", 1, core.WebhookDeliveryFailed)

	if eps, err := f.svc.ListEndpoints(ctx, adminB); err != nil || len(eps) != 0 {
		t.Fatalf("org B lists %v, %v", eps, err)
	}
	_, err := f.svc.GetEndpoint(ctx, adminB, ep.ID)
	wantCode(t, "GetEndpoint", err, connect.CodeNotFound)
	enabled := false
	_, err = f.svc.UpdateEndpoint(ctx, adminB, ep.ID, webhookout.EndpointPatch{Enabled: &enabled})
	wantCode(t, "UpdateEndpoint", err, connect.CodeNotFound)
	_, _, err = f.svc.RotateSecret(ctx, adminB, ep.ID, nil)
	wantCode(t, "RotateSecret", err, connect.CodeNotFound)
	_, err = f.svc.ListDeliveries(ctx, adminB, ep.ID, webhookout.DeliveryFilter{})
	wantCode(t, "ListDeliveries", err, connect.CodeNotFound)
	_, err = f.svc.Redeliver(ctx, adminB, d)
	wantCode(t, "Redeliver", err, connect.CodeNotFound)
	err = f.svc.DeleteEndpoint(ctx, adminB, ep.ID)
	wantCode(t, "DeleteEndpoint", err, connect.CodeNotFound)

	if got, err := f.svc.GetEndpoint(ctx, adminA, ep.ID); err != nil || !got.Enabled {
		t.Fatalf("org A's endpoint after org B's attempts = %+v, %v", got, err)
	}
	if len(f.starts.ids) != 0 {
		t.Fatalf("org B started %v", f.starts.ids)
	}
}

func TestRotateSecret_KeepsThePreviousForTheOverlap(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := person()
	ep, first := f.create(t, ctx, adminA)
	second, until, err := f.svc.RotateSecret(ctx, adminA, ep.ID, nil)
	if err != nil || second == first || !strings.HasPrefix(second, "whsec_") {
		t.Fatalf("RotateSecret = %q, %v", second, err)
	}
	if d := time.Until(until); d < 23*time.Hour || d > 25*time.Hour {
		t.Fatalf("the previous secret signs until %v, want about a day from now", until)
	}
	active, _ := store.ListActiveWebhookEndpointSecrets(context.Background(), f.env.ORM, ep.ID, time.Now())
	if len(active) != 2 || !strings.HasSuffix(string(active[0].SecretSealed), second) || !strings.HasSuffix(string(active[1].SecretSealed), first) {
		t.Fatalf("active secrets = %d, want the new then the previous", len(active))
	}
	week := 8 * 24 * time.Hour
	_, _, err = f.svc.RotateSecret(ctx, adminA, ep.ID, &week)
	wantCode(t, "an overlap over 7 days", err, connect.CodeInvalidArgument)
	zero := time.Duration(0)
	if _, _, err := f.svc.RotateSecret(ctx, adminA, ep.ID, &zero); err != nil {
		t.Fatal(err)
	}
	if active, _ := store.ListActiveWebhookEndpointSecrets(context.Background(), f.env.ORM, ep.ID, time.Now().Add(time.Second)); len(active) != 1 {
		t.Fatalf("after a rotation with no overlap, %d secrets sign", len(active))
	}
}

func seedDelivery(t *testing.T, f *fixture, ep *core.WebhookEndpoint, run string, seq int64, status core.WebhookDeliveryStatus) string {
	t.Helper()
	ctx := context.Background()
	id := core.WebhookDeliveryID(ep.ID, run, seq)
	if _, err := store.EnsureWebhookDelivery(ctx, f.env.ORM, &core.WebhookDelivery{
		ID: id, EndpointID: ep.ID, OrgID: ep.OrgID, RunID: run, Seq: seq, EventType: core.RunLogRunCompleted,
		CreatedAt: time.Date(2026, 11, 30, 12, 0, int(seq), 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	code := 500
	if _, err := store.RecordWebhookDeliveryAttempt(ctx, f.env.ORM, core.WebhookDeliveryAttempt{
		DeliveryID: id, AttemptedAt: time.Now(), StatusCode: &code, Error: "the endpoint answered 500",
	}); err != nil {
		t.Fatal(err)
	}
	if status == core.WebhookDeliveryFailed {
		if err := store.FailWebhookDelivery(ctx, f.env.ORM, id, "retries exhausted", time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// A settled delivery is redelivered under its own id (so the same
// webhook-id); one in flight, or to a disabled endpoint, is refused.
func TestRedeliver(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := person()
	ep, _ := f.create(t, ctx, adminA)
	failed := seedDelivery(t, f, ep, "run-1", 1, core.WebhookDeliveryFailed)
	pending := seedDelivery(t, f, ep, "run-1", 2, core.WebhookDeliveryPending)

	d, err := f.svc.Redeliver(ctx, adminA, failed)
<<<<<<< HEAD
	if err != nil || d.Status != core.WebhookDeliveryPending || len(f.starts.ids) != 1 || f.starts.ids[0] != failed {
=======
	if err != nil || d.Status != core.WebhookDeliveryPending || len(f.starts.ids) != 0 || d.DispatchGeneration != 1 || !d.DispatchPending {
>>>>>>> refs/remotes/origin/main
		t.Fatalf("Redeliver = %+v, %v; started %v", d, err, f.starts.ids)
	}
	if row, _ := store.LoadWebhookDelivery(context.Background(), f.env.ORM, failed); row.Status != core.WebhookDeliveryPending || row.Attempts != 1 {
		t.Fatalf("redelivered row = %+v, want pending with its attempt kept", row)
	}
	_, err = f.svc.Redeliver(ctx, adminA, pending)
	wantCode(t, "a pending delivery", err, connect.CodeFailedPrecondition)

<<<<<<< HEAD
	_ = store.FailWebhookDelivery(context.Background(), f.env.ORM, failed, "", time.Now())
	f.starts.busy = true
	_, err = f.svc.Redeliver(ctx, adminA, failed)
	wantCode(t, "a delivery whose workflow still runs", err, connect.CodeFailedPrecondition)
	f.starts.busy = false

	// A workflow that cannot start leaves the delivery as it was, so the
	// retry the error asks for is not refused as in flight.
	_ = store.FailWebhookDelivery(context.Background(), f.env.ORM, failed, "", time.Now())
	f.starts.down = true
	_, err = f.svc.Redeliver(ctx, adminA, failed)
	wantCode(t, "a redelivery whose workflow did not start", err, connect.CodeUnavailable)
	if row, _ := store.LoadWebhookDelivery(context.Background(), f.env.ORM, failed); row.Status != core.WebhookDeliveryFailed || row.CompletedAt == nil {
		t.Fatalf("row after a failed start = %+v, want it failed and completed as before", row)
	}
	f.starts.down = false
	if _, err := f.svc.Redeliver(ctx, adminA, failed); err != nil {
		t.Fatalf("retrying a redelivery whose start failed: %v", err)
	}
	_ = store.FailWebhookDelivery(context.Background(), f.env.ORM, failed, "", time.Now())
=======
	bg := context.Background()
	intents, err := store.ListWebhookDispatches(bg, f.env.ORM, 10)
	if err != nil || len(intents) != 1 || intents[0].ID != failed {
		t.Fatalf("dispatch intents = %+v, %v", intents, err)
	}
	if err := store.AckWebhookDispatch(bg, f.env.ORM, failed, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.FailWebhookDeliveryGeneration(bg, f.env.ORM, failed, 1, "exhausted", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	// Starter availability is irrelevant to accepting the next durable intent.
	f.starts.down = true
	d, err = f.svc.Redeliver(ctx, adminA, failed)
	if err != nil || d.DispatchGeneration != 2 || !d.DispatchPending || len(f.starts.ids) != 0 {
		t.Fatalf("second durable redelivery = %+v, %v", d, err)
	}
	if err := store.AckWebhookDispatch(bg, f.env.ORM, failed, 1); err != nil {
		t.Fatal(err)
	}
	if err := store.FailWebhookDeliveryGeneration(bg, f.env.ORM, failed, 1, "stale", time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	row, err := store.LoadWebhookDelivery(bg, f.env.ORM, failed)
	if err != nil || row.Status != core.WebhookDeliveryPending || !row.DispatchPending || row.DispatchGeneration != 2 {
		t.Fatalf("stale writes changed new generation: %+v, %v", row, err)
	}
>>>>>>> refs/remotes/origin/main

	off := false
	if _, err := f.svc.UpdateEndpoint(ctx, adminA, ep.ID, webhookout.EndpointPatch{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	_ = store.FailWebhookDelivery(context.Background(), f.env.ORM, failed, "", time.Now())
	_, err = f.svc.Redeliver(ctx, adminA, failed)
	wantCode(t, "a delivery to a disabled endpoint", err, connect.CodeFailedPrecondition)
	_, err = f.svc.Redeliver(ctx, adminA, "whd-nope")
	wantCode(t, "a missing delivery", err, connect.CodeNotFound)
}

func TestListDeliveries_PagesWithAttempts(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := person()
	ep, _ := f.create(t, ctx, adminA)
	for seq := int64(1); seq <= 3; seq++ {
		seedDelivery(t, f, ep, "run-1", seq, core.WebhookDeliveryFailed)
	}
	page, err := f.svc.ListDeliveries(ctx, adminA, ep.ID, webhookout.DeliveryFilter{PageSize: 2})
	if err != nil || len(page.Deliveries) != 2 || page.NextPageToken == "" || page.Deliveries[0].Seq != 3 {
		t.Fatalf("first page = %+v, %v", page, err)
	}
	first := page.Deliveries[0]
	if len(first.Attempts) != 1 || *first.Attempts[0].StatusCode != 500 || first.MessageID != delivery.MessageID(first.ID) {
		t.Fatalf("delivery = %+v", first)
	}
	rest, err := f.svc.ListDeliveries(ctx, adminA, ep.ID, webhookout.DeliveryFilter{PageSize: 2, PageToken: page.NextPageToken})
	if err != nil || len(rest.Deliveries) != 1 || rest.Deliveries[0].Seq != 1 || rest.NextPageToken != "" {
		t.Fatalf("second page = %+v, %v", rest, err)
	}
	_, err = f.svc.ListDeliveries(ctx, adminA, ep.ID, webhookout.DeliveryFilter{PageToken: "garbage"})
	wantCode(t, "a bad page token", err, connect.CodeInvalidArgument)
}

// Enabling an endpoint the failures disabled clears its streak and reason.
func TestUpdateEndpoint_ReenableClearsTheFailureStreak(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := person()
	ep, _ := f.create(t, ctx, adminA)
	bg := context.Background()
	_ = store.MarkWebhookEndpointAttempt(bg, f.env.ORM, ep.ID, false, time.Now().Add(-100*time.Hour))
	if got, err := store.DisableFailingWebhookEndpoint(bg, f.env.ORM, ep.ID, time.Now().Add(-72*time.Hour), time.Now()); err != nil || got == nil {
		t.Fatalf("disable = %v, %v", got, err)
	}
	on := true
	url := "https://hooks.example.com/v2"
	got, err := f.svc.UpdateEndpoint(ctx, adminA, ep.ID, webhookout.EndpointPatch{Enabled: &on, URL: &url})
	if err != nil || !got.Enabled || got.DisabledReason != "" || got.FailingSince != nil || got.URL != url {
		t.Fatalf("re-enabled = %+v, %v", got, err)
	}
	if err := f.svc.DeleteEndpoint(ctx, adminA, ep.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.svc.GetEndpoint(ctx, adminA, ep.ID)
	wantCode(t, "a deleted endpoint", err, connect.CodeNotFound)
}
