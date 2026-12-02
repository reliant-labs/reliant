// Copyright (c) 2025 Reliant Labs
package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/activity"
	"go.temporal.io/sdk/workflow"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/webhookout/sender"
	"github.com/reliant-labs/reliant/internal/webhookout/signing"
)

// receiver is a webhook receiver that answers with the next code of its
// script (the last one repeats) and records what it received.
type receiver struct {
	mu       sync.Mutex
	script   []int
	requests []received
}

type received struct {
	header http.Header
	body   []byte
}

func (r *receiver) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	body, _ := io.ReadAll(req.Body)
	r.mu.Lock()
	r.requests = append(r.requests, received{header: req.Header.Clone(), body: body})
	code := r.script[min(len(r.requests), len(r.script))-1]
	r.mu.Unlock()
	w.WriteHeader(code)
}

func (r *receiver) got() []received {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]received(nil), r.requests...)
}

// fixture is a store with one endpoint (pointing at a receiver) and one event,
// a recorded delivery of the event to the endpoint, and the activities.
type fixture struct {
	store    *memStore
	recv     *receiver
	secret   string
	delivery string
	acts     *Activities
	events   []activity.Event
}

func newFixture(t *testing.T, script ...int) *fixture {
	t.Helper()
	f := &fixture{store: newMemStore(), recv: &receiver{script: script}}
	srv := netguardtest.NewServer(t, f.recv)
	f.secret = f.store.addEndpoint("whe_1", "org-1", srv.URL+"/hooks")
	f.store.addEvent("run-1", 3, core.RunLogRunCompleted)
	f.delivery = core.WebhookDeliveryID("whe_1", "run-1", 3)
	if _, err := f.store.EnsureWebhookDelivery(context.Background(), &core.WebhookDelivery{
		ID: f.delivery, EndpointID: "whe_1", OrgID: "org-1", RunID: "run-1", Seq: 3, EventType: core.RunLogRunCompleted,
	}); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	acts, err := NewActivities(ActivityDeps{
		Endpoints: f.store, Secrets: f.store, Deliveries: f.store, Events: f.store, Vault: fakeVault{f.store},
		Sender: newSender(t, netguardtest.Guard()),
		Activity: activity.WriterFunc(func(_ context.Context, ev activity.Event) error {
			mu.Lock()
			defer mu.Unlock()
			f.events = append(f.events, ev)
			return nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.acts = acts
	return f
}

// runWorkflow runs the delivery workflow in the Temporal test environment,
// with the real activities. Retry intervals are skipped by its clock.
func (f *fixture) runWorkflow(t *testing.T) *AttemptOutput {
	t.Helper()
	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(DeliveryWorkflow, workflow.RegisterOptions{Name: WorkflowName})
	env.RegisterActivityWithOptions(f.acts.Attempt, activityOpts(AttemptActivityName))
	env.RegisterActivityWithOptions(f.acts.Settle, activityOpts(SettleActivityName))
	env.ExecuteWorkflow(WorkflowName, DeliveryInput{DeliveryID: f.delivery})
	if !env.IsWorkflowCompleted() {
		t.Fatal("the delivery workflow did not complete")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("the delivery workflow failed: %v", err)
	}
	var out AttemptOutput
	if err := env.GetWorkflowResult(&out); err != nil {
		t.Fatal(err)
	}
	return &out
}

// Every attempt is signed per Standard Webhooks with the endpoint's secret,
// carries the envelope, and, retried, keeps the same webhook-id: a receiver
// dedupes on it. The delivery ends succeeded after the first 2xx, with each
// attempt in the log.
func TestDeliveryWorkflow_RetriesUntilA2xxWithOneMessageID(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 500, 503, 204)
	out := f.runWorkflow(t)
	if out.Status != core.WebhookDeliverySucceeded || out.Attempt != 3 || out.StatusCode != 204 {
		t.Fatalf("workflow result = %+v, want succeeded on attempt 3 with 204", out)
	}
	reqs := f.recv.got()
	if len(reqs) != 3 {
		t.Fatalf("receiver got %d requests, want 3", len(reqs))
	}
	key, err := signing.DecodeSecret(f.secret)
	if err != nil {
		t.Fatal(err)
	}
	want := MessageID(f.delivery)
	for i, r := range reqs {
		if id := r.header.Get(signing.HeaderID); id != want {
			t.Errorf("attempt %d webhook-id = %q, want the delivery's %q on every attempt", i+1, id, want)
		}
		if err := signing.Verify(key, r.header, r.body, time.Now(), 0); err != nil {
			t.Errorf("attempt %d does not verify with the endpoint's secret: %v", i+1, err)
		}
		if ct := r.header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("attempt %d Content-Type = %q", i+1, ct)
		}
	}
	var env Envelope
	if err := json.Unmarshal(reqs[0].body, &env); err != nil {
		t.Fatal(err)
	}
	if env.Type != "run.completed" || env.Data.RunID != "run-1" || env.Data.Seq != 3 || env.Data.EventVersion != 1 ||
		env.Timestamp != "2026-11-30T12:00:00.123456789Z" || !strings.Contains(string(env.Data.Payload), `"workflow_name":"triage"`) {
		t.Fatalf("envelope = %+v (%s)", env, env.Data.Payload)
	}

	d, _ := f.store.LoadWebhookDelivery(context.Background(), f.delivery)
	if d.Status != core.WebhookDeliverySucceeded || d.Attempts != 3 {
		t.Fatalf("delivery log = %+v, want succeeded after 3 attempts", d)
	}
	attempts := f.store.attempts[f.delivery]
	if len(attempts) != 3 || attempts[0].Succeeded || *attempts[0].StatusCode != 500 || !attempts[2].Succeeded {
		t.Fatalf("attempts = %+v", attempts)
	}
	if ep, _ := f.store.LoadWebhookEndpoint(context.Background(), "whe_1"); ep.FailingSince != nil {
		t.Fatalf("a success left the endpoint failing since %v", ep.FailingSince)
	}
}

// An endpoint that fails for the whole retry window: the delivery settles as
// failed, the endpoint is disabled, and the disable is on the activity stream.
//
// The activities read their own clock, which the test environment's skipped
// retry intervals do not move, so the fixture's clock advances 3 hours a read:
// the streak the endpoint builds spans the retry window by the time the
// window's retries are spent. (The test environment caps an unlimited retry
// policy at 10 attempts; a server never does.)
func TestDeliveryWorkflow_ExhaustedRetriesFailTheDeliveryAndDisableTheEndpoint(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 500)
	var mu sync.Mutex
	clock := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	f.acts.d.Now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(3 * time.Hour)
		return clock
	}
	out := f.runWorkflow(t)
	if out.Status != core.WebhookDeliveryFailed || !strings.Contains(out.Note, "retries exhausted") {
		t.Fatalf("workflow result = %+v, want failed with retries exhausted", out)
	}
	n := len(f.recv.got())
	if n < 10 {
		t.Fatalf("only %d attempts in a %v window", n, RetryWindow)
	}
	d, _ := f.store.LoadWebhookDelivery(context.Background(), f.delivery)
	if d.Status != core.WebhookDeliveryFailed || d.Attempts != n {
		t.Fatalf("delivery log = %+v, want failed with %d attempts", d, n)
	}
	ep, _ := f.store.LoadWebhookEndpoint(context.Background(), "whe_1")
	if ep.Enabled || ep.DisabledReason != core.WebhookDisabledFailing {
		t.Fatalf("endpoint = %+v, want disabled for failing", ep)
	}
	if len(f.events) != 1 {
		t.Fatalf("activity events = %+v, want one disable", f.events)
	}
	ev := f.events[0]
	if ev.Verb != "disable" || ev.Target.Kind != "webhook_endpoint" || ev.Target.ID != "whe_1" || ev.Scope != "org-1" ||
		ev.Actor.Kind != activity.ActorSystem || ev.Detail["reason"] != core.WebhookDisabledFailing {
		t.Fatalf("activity event = %+v", ev)
	}
}

// A disabled endpoint, or a purged event, settles the delivery as failed
// without sending anything.
func TestAttempt_GivesUpWithoutSending(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	f := newFixture(t, 204)
	f.store.endpoints["whe_1"].Enabled = false
	out, err := f.acts.Attempt(ctx, DeliveryInput{DeliveryID: f.delivery})
	if err != nil || out.Status != core.WebhookDeliveryFailed || !strings.Contains(out.Note, "disabled") {
		t.Fatalf("attempt to a disabled endpoint = %+v, %v", out, err)
	}

	g := newFixture(t, 204)
	delete(g.store.events, eventKey("run-1", 3))
	out, err = g.acts.Attempt(ctx, DeliveryInput{DeliveryID: g.delivery})
	if err != nil || out.Status != core.WebhookDeliveryFailed {
		t.Fatalf("attempt of a purged event = %+v, %v", out, err)
	}
	if n := len(f.recv.got()) + len(g.recv.got()); n != 0 {
		t.Fatalf("%d requests were sent", n)
	}
}

// During a rotation every delivery carries both signatures, newest first.
func TestAttempt_SignsWithBothSecretsDuringARotation(t *testing.T) {
	t.Parallel()
	f := newFixture(t, 200)
	next, _ := signing.NewSecret()
	expires := time.Now().Add(time.Hour)
	f.store.secrets["whe_1"][0].ExpiresAt = &expires
	f.store.secrets["whe_1"] = append(f.store.secrets["whe_1"], core.WebhookEndpointSecret{ID: "whe_1-s2", EndpointID: "whe_1", OrgID: "org-1", SecretSealed: []byte(next)})
	if _, err := f.acts.Attempt(context.Background(), DeliveryInput{DeliveryID: f.delivery}); err != nil {
		t.Fatal(err)
	}
	r := f.recv.got()[0]
	if sigs := strings.Split(r.header.Get(signing.HeaderSignature), " "); len(sigs) != 2 {
		t.Fatalf("webhook-signature = %q, want two signatures", r.header.Get(signing.HeaderSignature))
	}
	for _, s := range []string{f.secret, next} {
		key, _ := signing.DecodeSecret(s)
		if err := signing.Verify(key, r.header, r.body, time.Now(), 5*time.Minute); err != nil {
			t.Errorf("a receiver holding one of the rotation's secrets cannot verify: %v", err)
		}
	}
}

// Egress goes through the SSRF guard http/request@1 uses: loopback, metadata
// and private destinations are refused before a connection, a hostname that
// resolves to one too (DNS rebinding included, since the guard checks the
// address it dials), and a redirect is never followed. Each refusal is a
// failed attempt in the log.
func TestAttempt_RefusesPrivateDestinations(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	loopback := netguardtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("the guard let a request reach a loopback server")
	}))
	rebind := netguard.New()
	rebind.Resolve = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("10.1.2.3")}, nil }

	cases := []struct {
		name  string
		url   string
		guard *netguard.Guard
	}{
		{"loopback", loopback.URL + "/hook", netguard.New()},
		{"localhost", "http://localhost:9/hook", netguard.New()},
		{"cloud metadata", "http://169.254.169.254/computeMetadata/v1/", netguard.New()},
		{"private range", "https://10.0.0.7/hook", netguard.New()},
		{"ipv6 loopback", "http://[::1]:9/hook", netguard.New()},
		{"name resolving to a private address", "https://hooks.attacker.example/hook", rebind},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, 200)
			f.store.endpoints["whe_1"].URL = tc.url
			f.acts.d.Sender = newSender(t, tc.guard)
			out, err := f.acts.Attempt(ctx, DeliveryInput{DeliveryID: f.delivery})
			if err == nil {
				t.Fatalf("attempt to %s succeeded: %+v", tc.url, out)
			}
			a := f.store.attempts[f.delivery]
			if len(a) != 1 || a[0].Succeeded || a[0].StatusCode != nil || !strings.Contains(a[0].Error, "blocked") {
				t.Fatalf("attempt log = %+v, want one refused attempt", a)
			}
		})
	}

	t.Run("redirect", func(t *testing.T) {
		f := newFixture(t, 200)
		redirector := netguardtest.NewServer(t, http.RedirectHandler("http://169.254.169.254/", http.StatusFound))
		f.store.endpoints["whe_1"].URL = redirector.URL
		if _, err := f.acts.Attempt(ctx, DeliveryInput{DeliveryID: f.delivery}); err == nil {
			t.Fatal("a redirect counted as delivered")
		}
		if a := f.store.attempts[f.delivery]; len(a) != 1 || a[0].StatusCode == nil || *a[0].StatusCode != http.StatusFound {
			t.Fatalf("attempt log = %+v, want the 302 recorded as a failure", a)
		}
	})
}

// The fan-out is idempotent: a relay pass that dies after starting the
// deliveries (its outbox delete failed) fans the row out again on the next
// pass, and that records no second delivery and starts no second workflow.
// Only endpoints of the event's org whose filter admits it get one.
func TestRelay_FanOutIsIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newMemStore()
	s.addEndpoint("whe_all", "org-1", "https://a.example/")
	s.addEndpoint("whe_nodes", "org-1", "https://b.example/", core.RunLogNodeStarted)
	s.addEndpoint("whe_other_org", "org-2", "https://c.example/")
	s.outbox = []core.WebhookOutboxRow{{RunID: "run-1", Seq: 4, OrgID: "org-1", EventType: core.RunLogRunCompleted}}
	s.failDeletes = 1
	starter := &fakeStarter{}
	r := NewRelay(s, s, s, starter, "q")

	if n, err := r.RelayOnce(ctx); err == nil || n != 0 {
		t.Fatalf("first pass = %d, %v; want the delete's failure", n, err)
	}
	if n, err := r.RelayOnce(ctx); err != nil || n != 1 {
		t.Fatalf("second pass = %d, %v; want the row finished", n, err)
	}
	want := core.WebhookDeliveryID("whe_all", "run-1", 4)
	if len(starter.started) != 1 || starter.started[0] != want {
		t.Fatalf("started %v, want exactly [%s]", starter.started, want)
	}
	if len(s.deliveries) != 1 || s.deliveries[want] == nil {
		t.Fatalf("deliveries = %v, want one to whe_all", s.deliveries)
	}
	if len(s.outbox) != 0 {
		t.Fatalf("outbox = %v, want empty", s.outbox)
	}
}

func TestStart_RedeliveryReusesTheIDOnlyOnceClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	starter := &fakeStarter{}
	id := core.WebhookDeliveryID("whe_1", "run-1", 1)
	if err := Start(ctx, starter, "q", id, false); err != nil {
		t.Fatal(err)
	}
	if err := Start(ctx, starter, "q", id, false); err != nil {
		t.Fatalf("a repeated fan-out start = %v, want attached (nil)", err)
	}
	if err := Start(ctx, starter, "q", id, true); !errors.Is(err, ErrDeliveryInFlight) {
		t.Fatalf("a redelivery while in flight = %v, want ErrDeliveryInFlight", err)
	}
	starter.finish(id)
	if err := Start(ctx, starter, "q", id, false); err != nil || len(starter.started) != 1 {
		t.Fatalf("a fan-out start of a closed delivery started it again: %v, %v", err, starter.started)
	}
	if err := Start(ctx, starter, "q", id, true); err != nil || len(starter.started) != 2 || starter.started[1] != id {
		t.Fatalf("redelivery = %v, started %v; want the same id run again", err, starter.started)
	}
}

func TestMessageID_StableAndDotFree(t *testing.T) {
	t.Parallel()
	a := MessageID("whd-whe_1-run.with.dots-1")
	if a != MessageID("whd-whe_1-run.with.dots-1") || strings.Contains(a, ".") || !strings.HasPrefix(a, "msg_") {
		t.Fatalf("MessageID = %q", a)
	}
	if a == MessageID("whd-whe_1-run.with.dots-2") {
		t.Fatal("two deliveries share a message id")
	}
}

func newSender(t *testing.T, g *netguard.Guard) Sender {
	t.Helper()
	s, err := sender.New(sender.Deps{Guard: g})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
