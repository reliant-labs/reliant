package forgequery

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	authnv1 "k8s.io/api/authentication/v1"
	authzv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/reliant-labs/forge/pkg/pgtest"
	"github.com/reliant-labs/forge/pkg/queryapi"
	"github.com/reliant-labs/forge/pkg/testkit"
)

const (
	testNamespace = "shop-prod"
	ana           = "system:serviceaccount:shop-prod:dbquery-ana"
	platform      = "system:serviceaccount:platform:platform-api"
)

// cluster is a fake API server's two reviews: which token is whose, and which
// "user verb" pairs RBAC allows.
type cluster struct {
	tokens  map[string]string
	allowed []string
	// audiences the TokenReview answers with; nil echoes the request's.
	audiences []string
	reviews   []authzv1.SubjectAccessReviewSpec
}

func (c *cluster) client() *fake.Clientset {
	cs := fake.NewClientset()
	cs.PrependReactor("create", "tokenreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		tr := a.(k8stesting.CreateAction).GetObject().(*authnv1.TokenReview)
		user, ok := c.tokens[tr.Spec.Token]
		tr.Status.Authenticated = ok
		if ok {
			tr.Status.User = authnv1.UserInfo{Username: user, Extra: map[string]authnv1.ExtraValue{credentialIDExtra: {"JTI=abc"}}}
			tr.Status.Audiences = tr.Spec.Audiences
			if c.audiences != nil {
				tr.Status.Audiences = c.audiences
			}
		}
		return true, tr, nil
	})
	cs.PrependReactor("create", "subjectaccessreviews", func(a k8stesting.Action) (bool, runtime.Object, error) {
		sar := a.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview)
		c.reviews = append(c.reviews, sar.Spec)
		sar.Status.Allowed = slices.Contains(c.allowed, sar.Spec.User+" "+sar.Spec.ResourceAttributes.Verb)
		return true, sar, nil
	})
	return cs
}

func newCluster() *cluster {
	return &cluster{
		tokens:  map[string]string{"ana-token": ana, "platform-token": platform, "bo-token": "system:serviceaccount:shop-prod:dbquery-bo"},
		allowed: []string{ana + " dbquery", platform + " dbquery", platform + " dbquery-onbehalf"},
	}
}

func testConfig(t *testing.T, policy string) Config {
	t.Helper()
	return Config{
		Schema: ConfigSchema, Project: "shop", Env: "prod", Policy: policy,
		Members: map[string]Member{"ana": {Kind: "User", Name: "ana@acme.test"}},
		Databases: []Database{{
			Name: "ledger", Host: "127.0.0.1", Port: 1, Database: "ledger", Username: "ledger_ro",
			PasswordFile: filepath.Join(t.TempDir(), "password"), SSLMode: sslDisable,
		}},
	}
}

type harness struct {
	handler http.Handler
	audit   *bytes.Buffer
}

func newHarness(t *testing.T, cfg Config, c *cluster) harness {
	t.Helper()
	audit := &bytes.Buffer{}
	h, err := New(Options{Config: cfg, Kube: c.client(), Namespace: testNamespace, Audit: audit})
	if err != nil {
		t.Fatal(err)
	}
	return harness{handler: h, audit: audit}
}

func (h harness) post(t *testing.T, token string, req queryapi.Request) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, queryapi.QueryPath, bytes.NewReader(body))
	if token != "" {
		r.Header.Set(queryapi.TokenHeader, token)
	}
	w := httptest.NewRecorder()
	h.handler.ServeHTTP(w, r)
	return w
}

func (h harness) records(t *testing.T) []auditRecord {
	t.Helper()
	var out []auditRecord
	for _, line := range strings.Split(strings.TrimSpace(h.audit.String()), "\n") {
		if line == "" {
			continue
		}
		var r auditRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("audit line %q: %v", line, err)
		}
		out = append(out, r)
	}
	return out
}

func wantFailure(t *testing.T, w *httptest.ResponseRecorder, status int, code, reason string) queryapi.Error {
	t.Helper()
	var e queryapi.Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	if w.Code != status || e.Code != code || w.Header().Get(queryapi.ReasonHeader) != reason {
		t.Fatalf("got %d %s reason %q (%s), want %d %s reason %q", w.Code, e.Code, w.Header().Get(queryapi.ReasonHeader), e.Message, status, code, reason)
	}
	return e
}

var confirmed = queryapi.Request{SQL: "select 1", ConfirmEnv: "prod", Reason: "ISS-1"}

func TestOnlyATokenForThisComponentIsAccepted(t *testing.T) {
	c := newCluster()
	h := newHarness(t, testConfig(t, "audited"), c)
	wantFailure(t, h.post(t, "", confirmed), 401, "unauthenticated", "token_missing")
	wantFailure(t, h.post(t, "stolen", confirmed), 401, "unauthenticated", "token_refused")

	// An API server that ignored the requested audience: the token is not
	// known to be for this component.
	c.audiences = []string{"https://kubernetes.default.svc"}
	wantFailure(t, h.post(t, "ana-token", confirmed), 401, "unauthenticated", "token_refused")

	if h.audit.Len() != 0 || len(c.reviews) != 0 {
		t.Errorf("an unauthenticated request was reviewed or recorded: %v %s", c.reviews, h.audit)
	}
}

func TestAccessIsTheDbqueryVerbOnTheEnv(t *testing.T) {
	c := newCluster()
	h := newHarness(t, testConfig(t, "audited"), c)
	wantFailure(t, h.post(t, "bo-token", confirmed), 403, "permission_denied", "not_allowed")
	ra := c.reviews[0].ResourceAttributes
	want := authzv1.ResourceAttributes{Namespace: testNamespace, Group: "query.forge.dev", Resource: "environments", Name: "prod", Verb: "dbquery"}
	if *ra != want {
		t.Errorf("reviewed %+v, want %+v", *ra, want)
	}
	recs := h.records(t)
	if len(recs) != 1 || recs[0].Phase != phaseRefused || recs[0].Outcome != "not_allowed" || recs[0].SQL != "select 1" {
		t.Errorf("a refused caller's attempt must be on record once: %+v", recs)
	}
}

// A caller may name someone else only with the second verb: a member cannot
// put another person's name in the audit log.
func TestOnBehalfOfNeedsItsOwnVerb(t *testing.T) {
	c := newCluster()
	h := newHarness(t, testConfig(t, "audited"), c)
	req := confirmed
	req.OnBehalfOf = "bo@acme.test"
	wantFailure(t, h.post(t, "ana-token", req), 403, "permission_denied", "not_allowed")
}

func TestPolicyIsEnforcedInTheServer(t *testing.T) {
	for _, tc := range []struct {
		name, policy string
		req          queryapi.Request
		status       int
		code, reason string
	}{
		{"audited without a confirmation", "audited", queryapi.Request{SQL: "select 1", Reason: "why"}, 400, "failed_precondition", "confirmation_required"},
		{"audited confirming another env", "audited", queryapi.Request{SQL: "select 1", ConfirmEnv: "staging", Reason: "why"}, 400, "failed_precondition", "confirmation_required"},
		{"audited without a reason", "audited", queryapi.Request{SQL: "select 1", ConfirmEnv: "prod", Reason: "  "}, 400, "failed_precondition", "confirmation_required"},
		{"deny", "deny", confirmed, 403, "permission_denied", "policy_deny"},
		{"unknown database", "open", queryapi.Request{SQL: "select 1", Database: "nope"}, 400, "invalid_argument", "unknown_database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, testConfig(t, tc.policy), newCluster())
			wantFailure(t, h.post(t, "ana-token", tc.req), tc.status, tc.code, tc.reason)
			if recs := h.records(t); len(recs) != 1 || recs[0].Phase != phaseRefused {
				t.Errorf("want one refused line, got %+v", recs)
			}
		})
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

// If the start line cannot be written, nothing runs: the database, which is
// unreachable here, is never dialled.
func TestNothingRunsUnrecorded(t *testing.T) {
	cfg := testConfig(t, "open")
	h, err := New(Options{Config: cfg, Kube: newCluster().client(), Namespace: testNamespace, Audit: brokenWriter{}})
	if err != nil {
		t.Fatal(err)
	}
	wantFailure(t, harness{handler: h}.post(t, "ana-token", queryapi.Request{SQL: "select 1"}), 503, "unavailable", "audit_failed")
}

func TestAnUnmountedCredentialIsNamed(t *testing.T) {
	h := newHarness(t, testConfig(t, "open"), newCluster())
	wantFailure(t, h.post(t, "ana-token", queryapi.Request{SQL: "select 1"}), 400, "failed_precondition", "credential_missing")
	if recs := h.records(t); len(recs) != 2 || recs[1].Outcome != "credential_missing" {
		t.Errorf("want a start and an end line, got %+v", recs)
	}
}

// postgresDatabase boots a database holding one table and a role that may only
// read it, and returns the served database signing in as username.
func postgresDatabase(t *testing.T) (reader, owner Database) {
	t.Helper()
	testkit.Slow(t, "boots a real postgres (pgtest)")
	dsn, cleanup, err := pgtest.NewURL()
	if err != nil {
		t.Fatalf("pgtest.NewURL: %v", err)
	}
	t.Cleanup(cleanup)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(ctx) })
	role := fmt.Sprintf("fq_ro_%d_%d", os.Getpid(), time.Now().UnixNano()%1_000_000_000)
	ident := pgx.Identifier{role}.Sanitize()
	if _, err := conn.Exec(ctx, `CREATE TABLE entries (id int PRIMARY KEY, note text); INSERT INTO entries VALUES (1, 'rent');
		CREATE ROLE `+ident+` LOGIN PASSWORD 'ro-pass'; GRANT SELECT ON entries TO `+ident); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	t.Cleanup(func() { _, _ = conn.Exec(ctx, "DROP OWNED BY "+ident+"; DROP ROLE "+ident) })

	cfg := conn.Config()
	mount := func(name, password string) Database {
		file := filepath.Join(t.TempDir(), "password")
		if err := os.WriteFile(file, []byte(password), 0o600); err != nil {
			t.Fatal(err)
		}
		return Database{Name: name, Host: cfg.Host, Port: int(cfg.Port), Database: cfg.Database, PasswordFile: file, SSLMode: sslDisable, Replica: "ro"}
	}
	reader = mount("ledger", "ro-pass")
	reader.Username = role
	owner = mount("owned", cfg.Password)
	if owner.Username = cfg.User; cfg.Password == "" {
		if err := os.WriteFile(owner.PasswordFile, []byte("unused"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if net.ParseIP(cfg.Host) == nil && cfg.Host != "localhost" {
		t.Skipf("pgtest serves %s, not TCP", net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port))))
	}
	return reader, owner
}

func TestAQueryRunsAsTheReaderAndIsRecordedTwice(t *testing.T) {
	reader, owner := postgresDatabase(t)
	cfg := testConfig(t, "audited")
	cfg.Databases = []Database{reader, owner}
	h := newHarness(t, cfg, newCluster())

	req := queryapi.Request{Database: "ledger", SQL: "select id, note, current_setting('application_name') from entries", ConfirmEnv: "prod", Reason: "ISS-7"}
	w := h.post(t, "ana-token", req)
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var res queryapi.Response
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.RowCount != 1 || string(res.Rows[0].Values[0]) != "1" || string(res.Rows[0].Values[1]) != `"rent"` || res.Replica != "ro" || res.Database != "ledger" {
		t.Errorf("result %s", w.Body)
	}
	if got := string(res.Rows[0].Values[2]); got != `"forge-query `+res.AuditID+`"` {
		t.Errorf("application_name %s does not name audit id %s", got, res.AuditID)
	}

	recs := h.records(t)
	if len(recs) != 2 || recs[0].Phase != phaseStart || recs[1].Phase != phaseEnd {
		t.Fatalf("want a start and an end line, got %+v", recs)
	}
	start, end := recs[0], recs[1]
	if start.ID != res.AuditID || end.ID != res.AuditID || start.SQL != req.SQL || start.Reason != "ISS-7" || start.SQLSHA256 != res.SQLSHA256 {
		t.Errorf("start %+v", start)
	}
	// The real caller, next to the query.
	if start.Caller != ana || start.Member != "ana" || start.MemberSubject == nil || start.MemberSubject.Name != "ana@acme.test" || start.CredentialID != "JTI=abc" {
		t.Errorf("who: %+v", start)
	}
	if end.Outcome != "ok" || end.RowCount != 1 {
		t.Errorf("end %+v", end)
	}

	// A write is refused by dbquery, and recorded.
	w = h.post(t, "ana-token", queryapi.Request{Database: "ledger", SQL: "delete from entries", ConfirmEnv: "prod", Reason: "ISS-7"})
	wantFailure(t, w, 400, "invalid_argument", "not_read_only")

	// A role that can write is never signed in to a query.
	w = h.post(t, "platform-token", queryapi.Request{Database: "owned", SQL: "select 1", ConfirmEnv: "prod", Reason: "ISS-7", OnBehalfOf: "bo@acme.test"})
	wantFailure(t, w, 400, "failed_precondition", "writable_role")
	recs = h.records(t)
	if last := recs[len(recs)-1]; last.Outcome != "writable_role" || last.OnBehalfOf != "bo@acme.test" || last.Caller != platform {
		t.Errorf("last record %+v", last)
	}
}

func TestOneQueryAtATimeAndABudget(t *testing.T) {
	var c callers
	now := time.Now()
	release, _, reason := c.admit("ana", now)
	if reason != "" {
		t.Fatal(reason)
	}
	if _, _, reason := c.admit("ana", now); reason != "query_in_flight" {
		t.Errorf("second concurrent query: %q", reason)
	}
	if other, _, reason := c.admit("bo", now); reason != "" {
		t.Errorf("another caller is held up: %q", reason)
	} else {
		other()
	}
	release()
	for i := 1; i < queriesBurst; i++ {
		release, _, reason := c.admit("ana", now)
		if reason != "" {
			t.Fatalf("query %d: %q", i+1, reason)
		}
		release()
	}
	_, wait, reason := c.admit("ana", now)
	if reason != "rate_limited" || wait <= 0 || wait > queryEvery {
		t.Errorf("past the burst: %q %s", reason, wait)
	}
	if _, _, reason := c.admit("ana", now.Add(queryEvery)); reason != "" {
		t.Errorf("after the refill: %q", reason)
	}
}

func TestConfigRefusesWhatItCannotServeSafely(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"an unknown policy":            func(c *Config) { c.Policy = "approval" },
		"another schema":               func(c *Config) { c.Schema = "forge.query.config/v2" },
		"verify-full with no CA":       func(c *Config) { c.Databases[0].SSLMode = sslVerifyFull },
		"an unknown sslmode":           func(c *Config) { c.Databases[0].SSLMode = "prefer" },
		"a password inline, no file":   func(c *Config) { c.Databases[0].PasswordFile = "" },
		"two databases under one name": func(c *Config) { c.Databases = append(c.Databases, c.Databases[0]) },
	} {
		c := testConfig(t, "audited")
		change(&c)
		if err := c.validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
