package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/client"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
)

type receiptStarts struct{ ids map[string]int }

func (s *receiptStarts) ExecuteWorkflow(_ context.Context, opts client.StartWorkflowOptions, _ any, _ ...any) (client.WorkflowRun, error) {
	s.ids[opts.ID]++
	return nil, nil
}

type receiptCatalog struct {
	catalogpin.Repo
	reads  int
	before func(context.Context) error
}

func (s *receiptCatalog) PinProjectCatalog(ctx context.Context, scope db.CatalogPinScope) (string, error) {
	s.reads++
	if s.before != nil {
		if err := s.before(ctx); err != nil {
			return "", err
		}
	}
	return s.Repo.PinProjectCatalog(ctx, scope)
}

type receiptFixture struct {
	*storetest.Env
	now     time.Time
	starts  *receiptStarts
	catalog *receiptCatalog
	intake  *triggers.Intake
	relay   *Relay
	mux     *http.ServeMux
}

func newReceiptFixture(t *testing.T) *receiptFixture {
	t.Helper()
	f := &receiptFixture{Env: storetest.New(t), now: time.Now().UTC().Truncate(time.Millisecond),
		starts: &receiptStarts{ids: map[string]int{}}, mux: http.NewServeMux()}
	f.catalog = &receiptCatalog{Repo: catalogpintest.Repo(t, f.Repo)}
	f.intake = triggers.NewIntake(triggers.NewStores(f.Repo), f.starts, "test-queue").WithWorkflows(triggers.LaunchWorkflows{Repo: f.catalog, Pinner: f.catalog})
	f.relay = NewRelay(NewStores(f.Repo), f.intake, db.TestConnections(t, f.Repo), nil)
	f.relay.now = func() time.Time { return f.now }
	registry := NewRegistry()
	require.NoError(t, registry.Register(NewGitHubProvider(gitHubTestSecret)))
	events := NewEventsReceiver(EventsOptions{Store: NewStores(f.Repo), Inbox: NewStores(f.Repo), Intake: f.intake, Registry: registry, PublicURL: "https://reliant.example.com"})
	events.now = f.relay.now
	events.Register(f.mux.Handle)
	hooks := NewHooksReceiver(HooksOptions{Store: NewStores(f.Repo), Inbox: NewStores(f.Repo), Intake: f.intake})
	hooks.now = f.relay.now
	hooks.Register(f.mux.Handle)
	require.NoError(t, rowreads.Of(f.Repo).CreateProject(t.Context(), &db.Project{ID: "receipt-project", UserID: "alice", Name: "Receipt project", Path: t.TempDir(), CreatedAt: f.now, UpdatedAt: f.now, LastActive: f.now}))
	return f
}

func (f *receiptFixture) trigger(t *testing.T, id string, kind core.TriggerKind, at time.Time, enabled bool) {
	t.Helper()
	cfg := json.RawMessage(`{}`)
	if kind == core.TriggerKindIntegration {
		cfg = json.RawMessage(`{"integration":"github","events":["issues.*"]}`)
	}
	require.NoError(t, triggertest.Create(t.Context(), f.Repo, &core.Trigger{ID: id, Name: id, UserID: "alice", ProjectID: "receipt-project", Kind: kind, Enabled: enabled,
		Workflow: "builtin://agent", Config: cfg, NoMachine: true, CreatedAt: at, UpdatedAt: at}))
	if kind == core.TriggerKindWebhook {
		require.NoError(t, store.SetTriggerWebhookTokenHash(t.Context(), f.Repo.ORM(), id, triggers.HashWebhookToken(hookToken)))
	}
}

func (f *receiptFixture) grant(t *testing.T) {
	t.Helper()
	require.NoError(t, store.ReplaceIntegrationAccess(t.Context(), f.Repo.ORM(), "alice", "github", "11", f.now,
		[]core.IntegrationAccessGrant{{AccountKey: "98765", ResourceKey: "123456"}}))
}

func (f *receiptFixture) github(event, id string, body []byte) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/integrations/github/events", strings.NewReader(string(body)))
	r.Header = gitHubRequest(event, id, body, signGitHub(gitHubTestSecret, body)).Header
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *receiptFixture) hook(prefer, key string) *httptest.ResponseRecorder {
	return f.postHook(prefer, key, "", `{"body":"same"}`)
}

func (f *receiptFixture) postHook(prefer, key, proxyID, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/hooks/plain?password=query-secret", strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+hookToken)
	r.Header.Set("Cookie", "session=cookie-secret")
	r.Header.Set("Prefer", prefer)
	r.Header.Set("Idempotency-Key", key)
	if proxyID != "" {
		r.Header.Set("X-Request-Id", proxyID)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w
}

func (f *receiptFixture) count(t *testing.T, q string, want int) {
	t.Helper()
	var n int
	require.NoError(t, f.SQL.QueryRowContext(t.Context(), q).Scan(&n))
	require.Equal(t, want, n, q)
}

func (f *receiptFixture) drain(t *testing.T, n int) {
	t.Helper()
	for range n {
		worked, err := f.relay.ProcessOne(t.Context())
		require.NoError(t, err)
		require.True(t, worked)
	}
	worked, err := f.relay.ProcessOne(t.Context())
	require.NoError(t, err)
	require.False(t, worked)
}

func TestDeliveryInboxRetriesReadsAndFencesExpiredLease(t *testing.T) {
	f := newReceiptFixture(t)
	f.trigger(t, "alpha", core.TriggerKindIntegration, f.now, true)
	f.trigger(t, "zeta", core.TriggerKindIntegration, f.now, true)
	f.trigger(t, "future", core.TriggerKindIntegration, f.now.Add(time.Minute), true)
	f.trigger(t, "disabled", core.TriggerKindIntegration, f.now, false)
	f.grant(t)
	require.Equal(t, http.StatusOK, f.github("issues", "recover", gitHubFixture(t, "issues.opened")).Code)
	rows, err := NewStores(f.Repo).ClaimTriggerDeliveries(t.Context(), f.now, f.now.Add(time.Second), "crashed", 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	f.now = f.now.Add(2 * time.Second)
	f.catalog.before = func(context.Context) error {
		if f.catalog.reads == 1 {
			return context.DeadlineExceeded
		}
		return nil
	}
	worked, err := f.relay.ProcessOne(t.Context())
	require.NoError(t, err)
	require.True(t, worked)
	f.count(t, "SELECT count(*) FROM trigger_events", 1)
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox WHERE failures=1 AND completed_at IS NULL", 1)
	settled, err := NewStores(f.Repo).SettleTriggerDelivery(t.Context(), rows[0].ID, "crashed", core.TriggerDeliverySettlement{Now: f.now})
	require.NoError(t, err)
	require.False(t, settled)
	f.now = f.now.Add(2 * time.Second)
	f.drain(t, 1)
	f.count(t, "SELECT count(*) FROM trigger_events", 2)
	require.Len(t, f.starts.ids, 2, "partial processing can retry only the same fire ID")
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox WHERE completed_at IS NOT NULL", 1)
}

func TestDeliveryInboxRevokesBeforeOlderQueuedEventCanRoute(t *testing.T) {
	f := newReceiptFixture(t)
	f.trigger(t, "github", core.TriggerKindIntegration, f.now, true)
	f.grant(t)
	require.Equal(t, http.StatusOK, f.github("issues", "older", gitHubFixture(t, "issues.opened")).Code)
	require.Equal(t, http.StatusOK, f.github("installation", "uninstall", []byte(`{"action":"deleted","installation":{"id":98765}}`)).Code)
	f.count(t, "SELECT count(*) FROM integration_event_access", 0)
	f.drain(t, 2)
	f.count(t, "SELECT count(*) FROM trigger_events", 0)
}

func TestDeliveryInboxReplaysAfterWritingTheEvent(t *testing.T) {
	f := newReceiptFixture(t)
	f.trigger(t, "plain", core.TriggerKindWebhook, f.now, true)
	require.Equal(t, http.StatusAccepted, f.hook("respond-async", "crash-after-event").Code)
	rows, err := NewStores(f.Repo).ClaimTriggerDeliveries(t.Context(), f.now, f.now.Add(time.Minute), "dead-worker", 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	res, err := f.relay.process(t.Context(), rows[0])
	require.NoError(t, err)
	require.NotEmpty(t, res.EventID)
	// Simulate the worker crashing between the event transaction and its
	// receipt checkpoint. Even an unreadable current catalog cannot cause
	// the replay to replace the accepted event or evaluate a new key.
	f.now = f.now.Add(2 * time.Minute)
	f.catalog.before = func(context.Context) error {
		t.Fatal("replay re-read the catalog after accepting an event")
		return nil
	}
	f.drain(t, 1)
	f.count(t, "SELECT count(*) FROM trigger_events", 1)
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox WHERE completed_at IS NOT NULL", 1)
	assert.Len(t, f.starts.ids, 1)
}

func TestDeliveryInboxIgnoresProxyRequestIDsForDedupe(t *testing.T) {
	f := newReceiptFixture(t)
	f.trigger(t, "plain", core.TriggerKindWebhook, f.now, true)

	const sameBody = `{"body":"same"}`
	legacy := func(proxyID string) (reply struct {
		EventID   string `json:"event_id"`
		Duplicate bool   `json:"duplicate"`
	}) {
		t.Helper()
		response := f.postHook("", "", proxyID, sameBody)
		require.Equal(t, http.StatusAccepted, response.Code, response.Body.String())
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &reply))
		require.NotEmpty(t, reply.EventID)
		return reply
	}
	first, again := legacy("proxy-first"), legacy("proxy-retry")
	assert.False(t, first.Duplicate)
	assert.True(t, again.Duplicate)
	assert.Equal(t, first.EventID, again.EventID)
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox", 2)
	f.count(t, "SELECT count(*) FROM trigger_events", 1)

	async := func(key, proxyID, body string) string {
		t.Helper()
		response := f.postHook("respond-async", key, proxyID, body)
		require.Equal(t, http.StatusAccepted, response.Code, response.Body.String())
		assert.Equal(t, "respond-async", response.Header().Get("Preference-Applied"))
		var reply map[string]string
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &reply))
		assert.Equal(t, "pending", reply["status"])
		assert.NotContains(t, reply, "event_id")
		require.NotEmpty(t, reply["delivery_id"])
		return reply["delivery_id"]
	}
	// Reusing the same proxy ID catches accidental use as the inbox key.
	a, b := async("", "proxy-same", sameBody), async("", "proxy-same", sameBody)
	require.NotEqual(t, a, b)
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox", 4)
	f.drain(t, 2)
	for _, id := range []string{a, b} {
		event, err := rowreads.Of(f.Repo).GetTriggerEventByDedupe(t.Context(), core.TriggerEventKindWebhook, "plain:receipt:"+id)
		require.NoError(t, err)
		assert.Equal(t, 1, f.starts.ids[triggers.EventFireWorkflowID(event.ID)])
	}
	f.count(t, "SELECT count(*) FROM trigger_events", 3)

	keyed := async("event-key", "proxy-keyed", `{"body":"first"}`)
	assert.Equal(t, keyed, async("event-key", "proxy-keyed-retry", `{"body":"changed"}`))
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox", 5)
	f.drain(t, 1)
	f.count(t, "SELECT count(*) FROM trigger_events", 4)
	event, err := rowreads.Of(f.Repo).GetTriggerEventByDedupe(t.Context(), core.TriggerEventKindWebhook, "plain:key:event-key")
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"body": "first"}, event.Payload["body"], "the retry cannot replace the original payload")
	assert.Equal(t, 1, f.starts.ids[triggers.EventFireWorkflowID(event.ID)])
}

func TestDeliveryInboxLegacyResponseAndCallerRetry(t *testing.T) {
	f := newReceiptFixture(t)
	f.trigger(t, "plain", core.TriggerKindWebhook, f.now, true)
	f.catalog.before = func(context.Context) error { return errors.New("catalog unavailable") }
	bad := f.hook("", "retry")
	require.Equal(t, http.StatusServiceUnavailable, bad.Code, bad.Body.String())
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox WHERE failure_code='caller_notified_failure' AND dead_at IS NOT NULL", 1)
	f.now = f.now.Add(deliveryLease)
	f.drain(t, 0)
	f.catalog.before = nil
	ok := f.hook("", "retry")
	require.Equal(t, http.StatusAccepted, ok.Code, ok.Body.String())
	var answer, duplicate map[string]any
	require.NoError(t, json.Unmarshal(ok.Body.Bytes(), &answer))
	again := f.hook("", "retry")
	require.Equal(t, http.StatusAccepted, again.Code, again.Body.String())
	require.NoError(t, json.Unmarshal(again.Body.Bytes(), &duplicate))
	assert.NotEmpty(t, answer["event_id"])
	assert.Equal(t, answer["event_id"], duplicate["event_id"])
	assert.Equal(t, false, answer["duplicate"])
	assert.Equal(t, true, duplicate["duplicate"])
	assert.NotContains(t, answer, "delivery_id")
	for range 2 {
		require.Equal(t, http.StatusAccepted, f.hook("", "").Code)
	}
	f.count(t, "SELECT count(*) FROM trigger_delivery_inbox", 3)
	f.count(t, "SELECT count(*) FROM trigger_events", 2)
}

// The stored delivery carries the connection scope, so the worker's relay
// (which has no provider registry) applies the same rule as the receiver:
// a person who can see teams in two Linear workspaces gets workspace B's
// event only on the trigger connected to B, and no row at all on the
// trigger connected to A.
func TestDeliveryInboxKeepsTheConnectionScope(t *testing.T) {
	f := newReceiptFixture(t)
	registry := NewRegistry()
	require.NoError(t, registry.Register(linearLike{p: NewTestProvider("test-secret")}))
	events := NewEventsReceiver(EventsOptions{Store: NewStores(f.Repo), Inbox: NewStores(f.Repo), Intake: f.intake, Registry: registry, PublicURL: "https://api.example.com"})
	events.now = f.relay.now
	mux := http.NewServeMux()
	events.Register(mux.Handle)

	conns := db.TestConnections(t, f.Repo)
	connect := func(id, account string) string {
		c := &core.Connection{ID: id, OwnerKind: core.ConnectionOwnerUser, UserID: "alice", IntegrationID: "linear",
			AuthKind: core.ConnectionAuthOAuth2, Name: id, ExternalAccountID: &account, Status: core.ConnectionStatusActive,
			CreatedAt: f.now, UpdatedAt: f.now}
		require.NoError(t, conns.CreateConnection(t.Context(), c, nil,
			core.ConnectionEvent{ConnectionID: id, UserID: "alice", Kind: core.ConnectionEventCreated, Actor: "user:alice"}))
		return id
	}
	trigger := func(id, connection string) {
		require.NoError(t, triggertest.Create(t.Context(), f.Repo, &core.Trigger{ID: id, Name: id, UserID: "alice", ProjectID: "receipt-project",
			Kind: core.TriggerKindIntegration, Enabled: true, Workflow: "builtin://agent", NoMachine: true, ConnectionID: &connection,
			Config: json.RawMessage(`{"integration":"linear","events":["issue.*"]}`), CreatedAt: f.now, UpdatedAt: f.now}))
	}
	trigger("on-a", connect("conn-a", "ws-a"))
	trigger("on-b", connect("conn-b", "ws-b"))
	require.NoError(t, store.ReplaceIntegrationAccess(t.Context(), f.Repo.ORM(), "alice", "linear", "", f.now,
		[]core.IntegrationAccessGrant{{AccountKey: "ws-a", ResourceKey: "team-a"}, {AccountKey: "ws-b", ResourceKey: "team-b"}}))

	post := func(ev TestDelivery) {
		body, err := json.Marshal(ev)
		require.NoError(t, err)
		r := httptest.NewRequest(http.MethodPost, "/integrations/linear/events", strings.NewReader(string(body)))
		r.Header.Set(TestSignatureHeader, SignTestDelivery("test-secret", "https://api.example.com/integrations/linear/events", body))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	}
	post(issueInTeam("from-b", "ws-b", "team-b"))
	f.count(t, `SELECT count(*) FROM trigger_delivery_inbox WHERE payload->'Events'->0->>'ConnectionScoped' = 'true'`, 1)
	f.drain(t, 1)
	f.count(t, "SELECT count(*) FROM trigger_events", 1)
	f.count(t, "SELECT count(*) FROM trigger_events WHERE trigger_id = 'on-b'", 1)

	// A team alice cannot see writes nothing for either trigger.
	post(issueInTeam("hidden", "ws-a", "team-private"))
	f.drain(t, 1)
	f.count(t, "SELECT count(*) FROM trigger_events", 1)
}

// Against Postgres: an id it refuses is an unknown trigger, a read that fails
// is not.
func TestHooksReadFailureIsNotAnUnknownTrigger(t *testing.T) {
	f := newReceiptFixture(t)
	f.trigger(t, "plain", core.TriggerKindWebhook, f.now, true)
	post := func(id string) int {
		w := httptest.NewRecorder()
		f.mux.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/hooks/"+id+"/"+hookToken, strings.NewReader(`{}`)))
		return w.Code
	}
	for _, id := range []string{"nope", "plain%00", "plain%ff"} {
		assert.Equal(t, http.StatusNotFound, post(id), id)
	}
	_, err := f.SQL.ExecContext(t.Context(), `ALTER TABLE triggers RENAME TO triggers_away`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusServiceUnavailable, post("plain"))
	_, err = f.SQL.ExecContext(t.Context(), `ALTER TABLE triggers_away RENAME TO triggers`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusAccepted, post("plain"))
}
