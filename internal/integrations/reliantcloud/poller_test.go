// Copyright (c) 2025 Reliant Labs

package reliantcloud_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	cpcommon "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	vulnv1 "github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1"
	"github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1/controlplanev1connect"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/triggers"
)

const token = "rl_tok_secret"

var observed = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

// fakeCP is control-plane's VulnerabilityService feed: events per project,
// numbered per org, served page by page as ListVulnerabilityEvents does.
type fakeCP struct {
	controlplanev1connect.UnimplementedVulnerabilityServiceHandler
	mu       sync.Mutex
	events   []*vulnv1.VulnerabilityEvent
	seq      int
	refuse   connect.Code // answer every call with this code
	badAfter map[string]bool
	calls    []*vulnv1.ListVulnerabilityEventsRequest
	auth     []string
}

func (f *fakeCP) add(project, env, advisory, pkg string, sev cpcommon.VulnerabilitySeverity, fixed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	e := &vulnv1.VulnerabilityEvent{
		Cursor: strconv.Itoa(f.seq), Project: project, EnvironmentId: "env-" + env, EnvironmentName: env, ReleaseId: "rel-1",
		Advisory: &vulnv1.VulnerabilityAdvisory{Id: advisory, Severity: sev, Kev: advisory == "CVE-KEV"},
		Package:  &vulnv1.VulnerablePackage{Name: pkg, Version: "1.0.0", Purl: "pkg:npm/" + pkg + "@1.0.0"},
		FixState: cpcommon.VulnerabilityFixState_VULNERABILITY_FIX_STATE_NOT_FIXED, ObservedAt: timestamppb.New(observed),
	}
	if fixed {
		e.FixState, e.FixedVersions = cpcommon.VulnerabilityFixState_VULNERABILITY_FIX_STATE_FIXED, []string{"1.0.1"}
	}
	f.events = append(f.events, e)
}

func (f *fakeCP) ListVulnerabilityEvents(_ context.Context, req *connect.Request[vulnv1.ListVulnerabilityEventsRequest]) (*connect.Response[vulnv1.ListVulnerabilityEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Msg)
	f.auth = append(f.auth, req.Header().Get("Authorization"))
	if f.refuse != 0 {
		return nil, connect.NewError(f.refuse, errors.New("refused"))
	}
	if req.Header().Get("Authorization") != "Bearer "+token {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no token"))
	}
	m := req.Msg
	after := 0
	if m.GetCursor() != "" {
		n, err := strconv.Atoi(m.GetCursor())
		if err != nil || f.badAfter[m.GetProject()] {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("cursor is not one this service returned"))
		}
		after = n
	}
	out := &vulnv1.ListVulnerabilityEventsResponse{NextCursor: strconv.Itoa(after), HeadCursor: strconv.Itoa(after)}
	for _, e := range f.events {
		if e.GetProject() != m.GetProject() {
			continue
		}
		n, _ := strconv.Atoi(e.GetCursor())
		out.HeadCursor = strconv.Itoa(max(n, after))
		if n <= after {
			continue
		}
		if len(out.Events) == int(m.GetPageSize()) {
			out.HasMore = true
			continue
		}
		out.Events = append(out.Events, e)
		out.NextCursor = e.GetCursor()
	}
	return connect.NewResponse(out), nil
}

type rig struct {
	t      *testing.T
	cp     *fakeCP
	poller reliantcloud.Service
}

func newRig(t *testing.T) *rig {
	t.Helper()
	cp := &fakeCP{badAfter: map[string]bool{}}
	mux := http.NewServeMux()
	mux.Handle(controlplanev1connect.NewVulnerabilityServiceHandler(cp))
	srv := netguardtest.NewTLSServer(t, mux)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	p, err := reliantcloud.New(reliantcloud.Deps{BaseURL: srv.URL, Runner: httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)})
	require.NoError(t, err)
	return &rig{t: t, cp: cp, poller: p}
}

type staticCred struct{}

func (staticCred) ConnectionID() string      { return "conn_rc" }
func (staticCred) Params() map[string]string { return nil }
func (staticCred) Scrub(s string) string     { return strings.ReplaceAll(s, token, "[redacted]") }
func (staticCred) Apply(r *http.Request) error {
	r.Header.Set("Authorization", "Bearer "+token)
	return nil
}

func (r *rig) poll(cursor string, projects ...string) (*triggers.PollResult, error) {
	cfg := core.IntegrationConfig{Integration: reliantcloud.ID, Events: []string{reliantcloud.EventVulnerabilityFound},
		MatchAny: map[string][]string{"project": projects}}
	return r.poller.Poll(context.Background(), triggers.PollRequest{TriggerID: "trg-1", OwnerUserID: "alice",
		ConnectionID: "conn_rc", Credential: staticCred{}, Cursor: cursor, Config: cfg})
}

func (r *rig) must(cursor string, projects ...string) *triggers.PollResult {
	r.t.Helper()
	res, err := r.poll(cursor, projects...)
	require.NoError(r.t, err)
	require.NotEmpty(r.t, res.Cursor)
	return res
}

func ids(items []triggers.PollItem) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

// Enabling the trigger never fires on findings that were already there.
func TestBaselineIsEachProjectsHeadAndNoItems(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.cp.add("shop", "prod", "CVE-OLD", "lodash", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_CRITICAL, true)
	res := r.must("", "shop", "blog")
	assert.Empty(t, res.Items)
	assert.Empty(t, res.Gap)
	assert.JSONEq(t, `{"v":1,"p":{"blog":"0","shop":"1"}}`, res.Cursor)
	for _, a := range r.cp.auth {
		assert.Equal(t, "Bearer "+token, a, "every call carries the connection's credential")
	}

	again := r.must(res.Cursor, "shop", "blog")
	assert.Empty(t, again.Items, "nothing new since the baseline")
}

// New events become one item per (environment, advisory), merging the
// packages one advisory affects, with what the trigger matches and filters on.
func TestNewEventsAreOneItemPerEnvironmentAndAdvisory(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	base := r.must("", "shop")
	r.cp.add("shop", "prod", "CVE-1", "qs", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_MEDIUM, false)
	r.cp.add("shop", "prod", "CVE-1", "qs-legacy", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	r.cp.add("shop", "staging", "CVE-1", "qs", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_MEDIUM, false)
	r.cp.add("other", "prod", "CVE-9", "x", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_CRITICAL, true)

	res := r.must(base.Cursor, "shop")
	require.Equal(t, []string{"env-prod:CVE-1:true", "env-staging:CVE-1:false"}, ids(res.Items))
	prod := res.Items[0]
	assert.Equal(t, reliantcloud.EventVulnerabilityFound, prod.Type)
	assert.Equal(t, map[string]string{"project": "shop", "environment": "prod", "environment_id": "env-prod",
		"advisory_id": "CVE-1", "severity": "high", "kev": "false", "fixable": "true"}, prod.Attributes)
	assert.Equal(t, true, prod.Data["fixable"])
	assert.Equal(t, []any{"1.0.1"}, prod.Data["fixed_versions"])
	assert.Len(t, prod.Data["packages"], 2)
	assert.Equal(t, observed, prod.OccurredAt)
	require.NotNil(t, prod.Sender)
	assert.True(t, prod.Sender.Verified)
	assert.Equal(t, "false", res.Items[1].Attributes["fixable"], "staging's only package has no fix")
	// The data the manifest declares is JSON-serializable as the payload is stored.
	_, err := json.Marshal(prod.Data)
	require.NoError(t, err)

	assert.JSONEq(t, `{"v":1,"p":{"shop":"3"}}`, res.Cursor)
	assert.Empty(t, r.must(res.Cursor, "shop").Items)
}

// A burst is read page by page in one poll, up to the bound, and the rest the
// next poll: nothing is dropped.
func TestFixableObservationAfterMaximumPageBoundaryIsNotDedupedAsUnfixable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	base := r.must("", "shop")
	for range 2000 {
		r.cp.add("shop", "prod", "CVE-SPLIT", "legacy", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, false)
	}
	r.cp.add("shop", "prod", "CVE-SPLIT", "fixed", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	first := r.must(base.Cursor, "shop")
	require.Len(t, first.Items, 1)
	assert.Equal(t, false, first.Items[0].Data["fixable"])
	second := r.must(first.Cursor, "shop")
	require.Len(t, second.Items, 1)
	assert.Equal(t, true, second.Items[0].Data["fixable"])
	assert.NotEqual(t, first.Items[0].ID, second.Items[0].ID, "a skipped unfixable delivery cannot suppress the eligible run")
	assert.Empty(t, r.must(second.Cursor, "shop").Items)
}

func TestPagesAreFollowedAndNothingIsDropped(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	base := r.must("", "shop")
	for i := range 450 {
		r.cp.add("shop", "prod", "CVE-"+strconv.Itoa(i), "p", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_LOW, true)
	}
	res := r.must(base.Cursor, "shop")
	assert.Len(t, res.Items, 450)
	pages := 0
	for _, c := range r.cp.calls {
		if c.GetPageSize() == 200 {
			pages++
		}
	}
	assert.Equal(t, 3, pages)
}

// A project added to the match later is baselined alone; the others carry on.
func TestAProjectJoiningTheMatchIsBaselinedAlone(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	base := r.must("", "shop")
	r.cp.add("blog", "prod", "CVE-B", "b", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	r.cp.add("shop", "prod", "CVE-S", "s", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	res := r.must(base.Cursor, "shop", "blog")
	assert.Equal(t, []string{"env-prod:CVE-S:true"}, ids(res.Items), "blog's existing events are its baseline")
	assert.JSONEq(t, `{"v":1,"p":{"blog":"1","shop":"2"}}`, res.Cursor)
}

// A cursor the control plane refuses, or one this poller did not write,
// re-baselines and reports the gap: never a replay.
func TestAnUnusableCursorRebaselinesWithAGap(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.cp.add("shop", "prod", "CVE-1", "qs", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	res := r.must("garbage", "shop")
	assert.Empty(t, res.Items)
	assert.Contains(t, res.Gap, "not one this poller wrote")
	assert.JSONEq(t, `{"v":1,"p":{"shop":"1"}}`, res.Cursor)

	r.cp.add("shop", "prod", "CVE-2", "qs", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	r.cp.badAfter["shop"] = true
	res = r.must(`{"v":1,"p":{"shop":"1"}}`, "shop")
	assert.Empty(t, res.Items)
	assert.Contains(t, res.Gap, "refused project shop's cursor")
	assert.JSONEq(t, `{"v":1,"p":{"shop":"2"}}`, res.Cursor)
}

// A refused token is the connection's to fix: needs-reauth, which pauses the
// polls until it is reconnected.
func TestARefusedTokenNeedsReauth(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeUnauthenticated, connect.CodePermissionDenied} {
		r := newRig(t)
		r.cp.refuse = code
		_, err := r.poll("", "shop")
		var ce *httpaction.CredentialError
		require.ErrorAs(t, err, &ce, "code %v", code)
		assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
		assert.Contains(t, ce.Message, "vuln:read")
	}
}

type refusingCred struct{ staticCred }

func (refusingCred) Apply(*http.Request) error { return errors.New("credential refused") }

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type clientRunner struct{ client *http.Client }

func (r clientRunner) Client() *http.Client { return r.client }

func TestApplyRefusalNeverInvokesTransport(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	p, err := reliantcloud.New(reliantcloud.Deps{BaseURL: "https://admin.reliantapi.com", Runner: clientRunner{&http.Client{
		Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("unexpected transport invocation")
		}),
	}}})
	require.NoError(t, err)
	_, err = p.Poll(context.Background(), triggers.PollRequest{Credential: refusingCred{}, Config: core.IntegrationConfig{
		Events: []string{reliantcloud.EventVulnerabilityFound, "release.*"}, Match: map[string]string{"project": "shop"}}})
	require.ErrorContains(t, err, "credential refused")
	assert.Zero(t, calls.Load())
}

func TestRedirectNeverReachesDestination(t *testing.T) {
	t.Parallel()
	var destinationCalls atomic.Int32
	dest := netguardtest.NewTLSServer(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { destinationCalls.Add(1) }))
	origin := netguardtest.NewTLSServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer "+token, r.Header.Get("Authorization"))
		http.Redirect(w, r, dest.URL, http.StatusTemporaryRedirect)
	}))
	pool := x509.NewCertPool()
	pool.AddCert(origin.Certificate())
	pool.AddCert(dest.Certificate())
	p, err := reliantcloud.New(reliantcloud.Deps{BaseURL: origin.URL, Runner: httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)})
	require.NoError(t, err)
	_, err = p.Poll(context.Background(), triggers.PollRequest{Credential: staticCred{}, Config: core.IntegrationConfig{
		Events: []string{reliantcloud.EventVulnerabilityFound}, Match: map[string]string{"project": "shop"}}})
	require.Error(t, err)
	assert.Zero(t, destinationCalls.Load(), "redirect target gets neither request nor token")
}

func TestATriggerWithoutAProjectIsRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	_, err := r.poll("")
	require.ErrorContains(t, err, "names no forge project")
	assert.Empty(t, r.cp.calls)
}

func TestProjectsAreTheLiteralAndInputScopedMatch(t *testing.T) {
	t.Parallel()
	got := reliantcloud.Projects(core.IntegrationConfig{
		Match:    map[string]string{"project": "shop"},
		MatchAny: map[string][]string{"project": {"blog", "shop", " "}},
	})
	assert.Equal(t, []string{"blog", "shop"}, got)
}

// The manifest's base_url is https, so New accepts it, and the poller refuses
// any other scheme.
func TestBaseURLIsTheManifestsHTTPSOrigin(t *testing.T) {
	t.Parallel()
	m, err := catalog.MustBuiltin().Manifest(reliantcloud.ID, 1)
	require.NoError(t, err)
	_, err = reliantcloud.New(reliantcloud.Deps{BaseURL: m.GetConnection().GetBaseUrl(), Runner: httpaction.NewRunner(netguardtest.Guard())})
	require.NoError(t, err)
	_, err = reliantcloud.New(reliantcloud.Deps{BaseURL: "http://admin.reliantapi.com", Runner: httpaction.NewRunner(netguardtest.Guard())})
	require.Error(t, err)
	var trig []string
	for _, tr := range m.GetTriggers() {
		trig = append(trig, tr.GetId())
	}
	require.NotEmpty(t, trig)
	assert.Equal(t, reliantcloud.EventVulnerabilityFound, trig[0], "the hand-written trigger leads; the generated platform events follow")
	assert.Contains(t, trig, "release.health_verdict", "the platform event types are generated into the manifest")
}

// The poller delivers every trigger the manifest declares: vulnerability.found
// and each generated platform event type, so none says it is not delivered
// and none is refused at activation (triggers.PartialDelivery).
func TestEveryDeclaredTriggerIsDelivered(t *testing.T) {
	t.Parallel()
	m, err := catalog.MustBuiltin().Manifest(reliantcloud.ID, 1)
	require.NoError(t, err)
	p, err := reliantcloud.New(reliantcloud.Deps{BaseURL: m.GetConnection().GetBaseUrl(), Runner: httpaction.NewRunner(netguardtest.Guard())})
	require.NoError(t, err)
	delivered := p.DeliveredEvents()
	assert.Equal(t, reliantcloud.EventVulnerabilityFound, delivered[0])
	assert.Equal(t, append([]string{reliantcloud.EventVulnerabilityFound}, reliantcloud.PlatformEventTypes()...), delivered)
	var declared []string
	for _, tr := range m.GetTriggers() {
		assert.NotContains(t, tr.GetDescription(), "Not delivered yet", tr.GetId())
		declared = append(declared, tr.GetEvents()...)
	}
	assert.ElementsMatch(t, declared, delivered, "the manifest declares exactly what the poller delivers")
	assert.Empty(t, triggers.UndeliveredEvents([]string{"release.*", "issue.assigned", "alert.firing", "test.flake_detected"}, delivered))
	assert.True(t, slices.ContainsFunc(m.GetTriggers(), func(tr *reliantv1.TriggerSpec) bool {
		return slices.Contains(tr.GetEvents(), "issue.assigned")
	}), "the re-vendored proto's issue.assigned is a trigger")
}
