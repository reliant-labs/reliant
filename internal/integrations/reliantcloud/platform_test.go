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
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	cpcommon "github.com/reliant-labs/reliant/gen/controlplane/controlplane/v1"
	pev1 "github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1"
	peconnect "github.com/reliant-labs/reliant/gen/controlplane/services/platform_events/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/gen/controlplane/services/vulnerability/v1/controlplanev1connect"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
	"github.com/reliant-labs/reliant/internal/triggers"
)

// fakeLog is control-plane's PlatformEventsService: one org's log, numbered
// in commit order, filtered and paged as ListPlatformEvents is (cursors are
// the org's sequence, so they hold across filters).
type fakeLog struct {
	peconnect.UnimplementedPlatformEventsServiceHandler
	mu      sync.Mutex
	events  []*pev1.PlatformEvent
	seq     int
	refuse  connect.Code
	badAfer bool
	calls   []*pev1.ListPlatformEventsRequest
}

func (f *fakeLog) append(e *pev1.PlatformEvent) *pev1.PlatformEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	e.Cursor = strconv.Itoa(f.seq)
	if e.Id == "" {
		e.Id = "evt-" + e.Cursor
	}
	if e.OrgId == "" {
		e.OrgId = "org-acme"
	}
	if e.OccurredAt == nil {
		e.OccurredAt = timestamppb.New(observed)
	}
	e.RecordedAt = timestamppb.New(observed.Add(time.Second))
	e.AgentEligible = true
	f.events = append(f.events, e)
	return e
}

// verdict appends a release.health_verdict event.
func (f *fakeLog) verdict(project, env, workload, verdict string) *pev1.PlatformEvent {
	return f.append(&pev1.PlatformEvent{
		Type: "release.health_verdict", Project: project, Workload: workload,
		Environment: &pev1.PlatformEventEnvironment{Id: "env-" + env, Name: env, Kind: "persistent"},
		Release:     &pev1.PlatformEventRelease{Id: "rel-7", Version: "v1.7.44", Commit: "abc123"},
		Actor:       &pev1.PlatformEventActor{Kind: "system", Id: "release-health", Name: "release health", Via: "api"},
		Subject:     &pev1.PlatformEventSubject{Kind: "release", Id: "rel-7", Label: "v1.7.44"},
		Payload: &pev1.PlatformEvent_ReleaseHealthVerdict{ReleaseHealthVerdict: &pev1.ReleaseHealthVerdictEvent{
			Verdict: verdict, FailingCount: 2, PromotionId: "promo-1", Services: []string{"api"},
			Findings: []*pev1.PlatformEventFinding{{Check: "error_rate", Service: "api", Summary: "5xx up 4x"}},
		}},
	})
}

func (f *fakeLog) gate(project, env, gate, result string) *pev1.PlatformEvent {
	return f.append(&pev1.PlatformEvent{
		Type: "gate.recorded", Project: project,
		Environment: &pev1.PlatformEventEnvironment{Id: "env-" + env, Name: env, Kind: "persistent"},
		Payload:     &pev1.PlatformEvent_GateRecorded{GateRecorded: &pev1.GateRecordedEvent{Gate: gate, Result: result, Required: true}},
	})
}

func familyOf(t string) string { f, _, _ := strings.Cut(t, "."); return f }

func (f *fakeLog) selects(m *pev1.ListPlatformEventsRequest, e *pev1.PlatformEvent) bool {
	if len(m.GetTypes()) > 0 && !slices.ContainsFunc(m.GetTypes(), func(t string) bool {
		return t == e.GetType() || t == familyOf(e.GetType())+".*"
	}) {
		return false
	}
	if len(m.GetProjects()) > 0 && !slices.Contains(m.GetProjects(), e.GetProject()) {
		return false
	}
	if len(m.GetEnvironments()) > 0 && !slices.Contains(m.GetEnvironments(), e.GetEnvironment().GetId()) &&
		!slices.Contains(m.GetEnvironments(), e.GetEnvironment().GetName()) {
		return false
	}
	if len(m.GetWorkloads()) > 0 && !slices.Contains(m.GetWorkloads(), e.GetWorkload()) {
		return false
	}
	return true
}

func (f *fakeLog) ListPlatformEvents(_ context.Context, req *connect.Request[pev1.ListPlatformEventsRequest]) (*connect.Response[pev1.ListPlatformEventsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req.Msg)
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
		if err != nil || f.badAfer {
			return nil, connect.NewError(connect.CodeInvalidArgument, errors.New("cursor is not one this service returned; start again from head_cursor"))
		}
		after = n
	}
	size := int(m.GetPageSize())
	if size == 0 {
		size = 100
	}
	out := &pev1.ListPlatformEventsResponse{NextCursor: strconv.Itoa(after), HeadCursor: strconv.Itoa(after)}
	for _, e := range f.events {
		if !f.selects(m, e) {
			continue
		}
		n, _ := strconv.Atoi(e.GetCursor())
		out.HeadCursor = strconv.Itoa(max(n, after))
		if n <= after {
			continue
		}
		if len(out.Events) == size {
			out.HasMore = true
			continue
		}
		out.Events = append(out.Events, e)
		out.NextCursor = e.GetCursor()
	}
	return connect.NewResponse(out), nil
}

type platformRig struct {
	t    *testing.T
	log  *fakeLog
	cp   *fakeCP
	new  func() reliantcloud.Service
	poll reliantcloud.Service
}

func newPlatformRig(t *testing.T) *platformRig {
	t.Helper()
	log := &fakeLog{}
	cp := &fakeCP{badAfter: map[string]bool{}}
	mux := http.NewServeMux()
	mux.Handle(peconnect.NewPlatformEventsServiceHandler(log))
	mux.Handle(controlplanev1connect.NewVulnerabilityServiceHandler(cp))
	srv := netguardtest.NewTLSServer(t, mux)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	r := &platformRig{t: t, log: log, cp: cp}
	r.new = func() reliantcloud.Service {
		p, err := reliantcloud.New(reliantcloud.Deps{BaseURL: srv.URL, Runner: httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)})
		require.NoError(t, err)
		return p
	}
	r.poll = r.new()
	return r
}

func (r *platformRig) must(cfg core.IntegrationConfig, cursor string) *triggers.PollResult {
	r.t.Helper()
	cfg.Integration = reliantcloud.ID
	res, err := r.poll.Poll(context.Background(), triggers.PollRequest{TriggerID: "trg-1", OwnerUserID: "alice",
		ConnectionID: "conn_rc", Credential: staticCred{}, Cursor: cursor, Config: cfg})
	require.NoError(r.t, err)
	require.NotEmpty(r.t, res.Cursor)
	return res
}

func (r *platformRig) lastCall() *pev1.ListPlatformEventsRequest {
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	require.NotEmpty(r.t, r.log.calls)
	return r.log.calls[len(r.log.calls)-1]
}

func verdicts() core.IntegrationConfig {
	return core.IntegrationConfig{Events: []string{"release.health_verdict"}}
}

// Enabling a platform-event trigger never fires on the log's history: its
// first poll stores the head and returns nothing.
func TestPlatformBaselineIsTheLogsHeadAndNoItems(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	r.log.verdict("shop", "prod", "api", "fail")
	res := r.must(verdicts(), "")
	assert.Empty(t, res.Items)
	assert.Empty(t, res.Gap)
	assert.JSONEq(t, `{"v":1,"p":{},"e":"1"}`, res.Cursor)
	assert.Empty(t, r.cp.calls, "a trigger that follows no vulnerability.found never reads the vulnerability feed")

	again := r.must(verdicts(), res.Cursor)
	assert.Empty(t, again.Items, "nothing new since the baseline")
}

// A new event is one item: the type, the envelope's and the payload's
// routing attributes, and data rendered exactly as the generated schema
// declares it.
func TestPlatformEventIsOneItemWithTheGeneratedDataContract(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	base := r.must(verdicts(), "")
	e := r.log.verdict("shop", "prod", "api", "fail")

	res := r.must(verdicts(), base.Cursor)
	require.Len(t, res.Items, 1)
	it := res.Items[0]
	assert.Equal(t, "release.health_verdict:"+e.GetId(), it.ID)
	assert.Equal(t, "release.health_verdict", it.Type)
	assert.Equal(t, observed, it.OccurredAt)
	assert.Equal(t, map[string]string{
		"project": "shop", "environment": "prod", "environment_id": "env-prod", "environment_kind": "persistent",
		"workload": "api", "release_version": "v1.7.44", "verdict": "fail",
	}, it.Attributes)
	require.NotNil(t, it.Sender)
	assert.True(t, it.Sender.Verified)
	assert.Equal(t, reliantcloud.ID, it.Sender.ID)

	d := it.Data
	assert.Equal(t, e.GetId(), d["id"])
	assert.Equal(t, "fail", d["verdict"])
	assert.Equal(t, int64(2), d["failing_count"], "an integer is a JSON number")
	assert.Equal(t, observed.Format(time.RFC3339Nano), d["occurred_at"], "a Timestamp is RFC 3339")
	assert.Equal(t, map[string]any{"id": "env-prod", "name": "prod", "kind": "persistent"}, d["environment"])
	assert.Equal(t, map[string]any{"id": "rel-7", "version": "v1.7.44", "commit": "abc123"}, d["release"])
	assert.Equal(t, []any{"api"}, d["services"])
	assert.Equal(t, []any{map[string]any{"check": "error_rate", "service": "api", "summary": "5xx up 4x"}}, d["findings"])
	assert.Equal(t, "", d["reason_code"], "implicit presence: the zero value is present")
	assert.Equal(t, "", d["dedupe_key"])
	assert.Equal(t, true, d["agent_eligible"])
	assert.NotContains(t, d, "payload", "the payload is flattened beside the envelope")

	// Every key the delivery sets is one the generated schema declares,
	// and every required one is set: a filter that type-checks reads data
	// that is there.
	schema := triggerSchema(t, "release.health_verdict")
	props := schema["properties"].(map[string]any)
	for k := range d {
		assert.Contains(t, props, k, "data.%s is not in the generated schema", k)
	}
	for _, k := range schema["required"].([]any) {
		assert.Contains(t, d, k, "the schema requires data.%s", k)
	}
	_, err := json.Marshal(d)
	require.NoError(t, err, "data is stored as JSON")

	assert.Empty(t, r.must(verdicts(), res.Cursor).Items)
}

// triggerSchema is the manifest's generated data schema for one event type.
func triggerSchema(t *testing.T, event string) map[string]any {
	t.Helper()
	m, err := catalog.MustBuiltin().Manifest(reliantcloud.ID, 1)
	require.NoError(t, err)
	for _, tr := range m.GetTriggers() {
		if slices.Contains(tr.GetEvents(), event) {
			return tr.GetData().AsMap()
		}
	}
	t.Fatalf("no trigger for %s", event)
	return nil
}

// A message or optional field the event does not set is absent; a map is an
// object; two events of one change (a best-effort emitter's repeat) share an
// item id.
func TestPlatformPresenceMapsAndDedupeKey(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	cfg := core.IntegrationConfig{Events: []string{"alert.*", "test_run.recorded"}}
	base := r.must(cfg, "")
	alert := func() *pev1.PlatformEvent {
		return r.log.append(&pev1.PlatformEvent{Type: "alert.firing", DedupeKey: "HighErrorRate:api:firing:1700000000",
			Payload: &pev1.PlatformEvent_AlertFiring{AlertFiring: &pev1.AlertTransitionEvent{
				Rule: "HighErrorRate", Severity: "critical", Labels: map[string]string{"team": "payments"},
				StartedAt: timestamppb.New(observed),
			}}})
	}
	alert()
	alert()
	cov := 81.5
	r.log.append(&pev1.PlatformEvent{Type: "test_run.recorded", Project: "shop",
		Payload: &pev1.PlatformEvent_TestRunRecorded{TestRunRecorded: &pev1.TestRunRecordedEvent{Lane: "unit", Coverage: &cov}}})

	res := r.must(cfg, base.Cursor)
	require.Len(t, res.Items, 3)
	assert.Equal(t, res.Items[0].ID, res.Items[1].ID, "one change recorded twice is one item")
	assert.Equal(t, "alert.firing:HighErrorRate:api:firing:1700000000", res.Items[0].ID)
	a := res.Items[0].Data
	assert.Equal(t, map[string]any{"team": "payments"}, a["labels"])
	assert.Equal(t, map[string]any{}, a["annotations"], "a map is always present")
	assert.NotContains(t, a, "resolved_at", "an unset message is absent")
	assert.NotContains(t, a, "environment", "an event of no environment has none")
	assert.Equal(t, "", res.Items[0].Attributes["environment"], "but its attribute is set, empty")
	assert.Equal(t, "critical", res.Items[0].Attributes["severity"])

	tr := res.Items[2].Data
	assert.Equal(t, 81.5, tr["coverage"])
	assert.NotContains(t, tr, "coverage_delta", "an unset optional is absent")
	assert.Equal(t, "unit", res.Items[2].Attributes["lane"])
}

// The trigger's types and match go to the control plane, which filters in
// SQL; the poller still routes, so a wider filter never fires a trigger on
// what its match excludes.
func TestPlatformFiltersArePushedToTheControlPlane(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	cfg := core.IntegrationConfig{
		Events:   []string{"release.*", "gate.recorded", reliantcloud.EventVulnerabilityFound},
		Match:    map[string]string{"environment": "prod", "workload": "api"},
		MatchAny: map[string][]string{"project": {"shop", "blog"}, "environment_id": {"env-prod"}},
	}
	base := r.must(cfg, "")
	call := r.lastCall()
	assert.Equal(t, []string{"gate.recorded", "release.*"}, call.GetTypes(), "vulnerability.found is the feed's, never the log's")
	assert.Equal(t, []string{"blog", "shop"}, call.GetProjects())
	assert.Equal(t, []string{"env-prod", "prod"}, call.GetEnvironments(), "a name or an id")
	assert.Equal(t, []string{"api"}, call.GetWorkloads())
	assert.Empty(t, call.GetOrgId(), "the token's org is the log's")
	assert.False(t, call.GetIncludeIneligible())

	r.log.verdict("shop", "prod", "api", "fail")
	r.log.verdict("other", "prod", "api", "fail")
	r.log.verdict("shop", "staging", "api", "fail")
	r.log.gate("shop", "prod", "e2e", "fail")
	res := r.must(cfg, base.Cursor)
	var types []string
	for _, it := range res.Items {
		types = append(types, it.Type+"@"+it.Attributes["project"]+"/"+it.Attributes["environment"])
	}
	assert.Equal(t, []string{"release.health_verdict@shop/prod"}, types,
		"the log returned what the filters select (the gate has no workload)")

	f := func(events ...string) []string {
		types, _, _, _, follows := reliantcloud.PlatformFilters(core.IntegrationConfig{Events: events})
		require.True(t, follows, "%v follows the log", events)
		return types
	}
	assert.Nil(t, f("*"), `"*" asks for every type`)
	assert.Equal(t, []string{"issue.*"}, f("issue.*", "issue.new*", "github.push"), "a pattern that selects no platform type asks for none")
	assert.Equal(t, []string{"vulnerability.*"}, f("vulnerability.*"), "scan_completed is the log's")
	_, _, _, _, follows := reliantcloud.PlatformFilters(core.IntegrationConfig{Events: []string{reliantcloud.EventVulnerabilityFound}})
	assert.False(t, follows)
}

// A burst is read page by page, has_more followed up to the bound and the
// rest on the next poll; across a restart (a fresh poller from the stored
// cursor) every event is delivered exactly once.
func TestPlatformPagesAndRestartsLoseNothing(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	cfg := core.IntegrationConfig{Events: []string{"release.health_verdict"}, Match: map[string]string{"project": "shop"}}
	cursor := r.must(cfg, "").Cursor
	var want []string
	for i := range 2450 {
		project := "shop"
		if i%7 == 0 {
			project = "blog" // filtered server-side, never counted
		}
		if e := r.log.verdict(project, "prod", "api", "fail"); project == "shop" {
			want = append(want, "release.health_verdict:"+e.GetId())
		}
	}

	var got []string
	first := r.must(cfg, cursor)
	got = append(got, ids(first.Items)...)
	assert.Len(t, first.Items, 2000, "ten pages of 200 in one poll")
	assert.Equal(t, int32(200), r.lastCall().GetPageSize())

	// A restart: a new poller resumes from the stored cursor alone.
	r.poll = r.new()
	r.log.verdict("shop", "prod", "api", "pass")
	want = append(want, "release.health_verdict:evt-"+strconv.Itoa(r.log.seq))
	second := r.must(cfg, first.Cursor)
	got = append(got, ids(second.Items)...)
	assert.Equal(t, want, got, "in order, none missing, none twice")
	assert.Empty(t, r.must(cfg, second.Cursor).Items)
}

// A cursor the control plane refuses re-baselines with a gap, never a
// replay; the vulnerability feed's cursors are untouched.
func TestPlatformRefusedCursorRebaselinesWithAGap(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	cfg := core.IntegrationConfig{Events: []string{"vulnerability.*"}, Match: map[string]string{"project": "shop"}}
	base := r.must(cfg, "")
	assert.JSONEq(t, `{"v":1,"p":{"shop":"0"},"e":"0"}`, base.Cursor, "one trigger, both feeds")

	r.log.append(&pev1.PlatformEvent{Type: "vulnerability.scan_completed", Project: "shop",
		Payload: &pev1.PlatformEvent_VulnerabilityScanCompleted{VulnerabilityScanCompleted: &pev1.VulnerabilityScanCompletedEvent{
			NewBySeverity: &pev1.PlatformEventSeverityCounts{Critical: 1}}}})
	r.cp.add("shop", "prod", "CVE-1", "qs", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	both := r.must(cfg, base.Cursor)
	require.Len(t, both.Items, 2)
	assert.Equal(t, reliantcloud.EventVulnerabilityFound, both.Items[0].Type)
	assert.Equal(t, "vulnerability.scan_completed", both.Items[1].Type)
	assert.Equal(t, map[string]any{"critical": int64(1), "high": int64(0), "medium": int64(0), "low": int64(0), "unknown": int64(0)},
		both.Items[1].Data["new_by_severity"])

	r.log.append(&pev1.PlatformEvent{Type: "vulnerability.scan_completed", Project: "shop",
		Payload: &pev1.PlatformEvent_VulnerabilityScanCompleted{VulnerabilityScanCompleted: &pev1.VulnerabilityScanCompletedEvent{}}})
	r.log.badAfer = true
	res := r.must(cfg, both.Cursor)
	assert.Empty(t, res.Items)
	assert.Contains(t, res.Gap, "refused the platform event cursor")
	assert.JSONEq(t, `{"v":1,"p":{"shop":"1"},"e":"2"}`, res.Cursor)
}

// A trigger that starts following the log (an edit adds a platform type to
// a vulnerability.found trigger, whose stored cursor predates the log) is
// baselined on it alone: no gap, no replay, the feed carries on.
func TestPlatformJoiningTriggerIsBaselinedAlone(t *testing.T) {
	t.Parallel()
	r := newPlatformRig(t)
	r.log.verdict("shop", "prod", "api", "fail")
	r.cp.add("shop", "prod", "CVE-1", "qs", cpcommon.VulnerabilitySeverity_VULNERABILITY_SEVERITY_HIGH, true)
	cfg := core.IntegrationConfig{Events: []string{reliantcloud.EventVulnerabilityFound, "release.health_verdict"}, Match: map[string]string{"project": "shop"}}
	res := r.must(cfg, `{"v":1,"p":{"shop":"0"}}`)
	assert.Equal(t, []string{"env-prod:CVE-1:true"}, ids(res.Items), "the log's history is its baseline")
	assert.Empty(t, res.Gap)
	assert.JSONEq(t, `{"v":1,"p":{"shop":"1"},"e":"1"}`, res.Cursor)

	// And one that stops following it drops its position.
	res = r.must(core.IntegrationConfig{Events: []string{reliantcloud.EventVulnerabilityFound}, Match: map[string]string{"project": "shop"}}, res.Cursor)
	assert.JSONEq(t, `{"v":1,"p":{"shop":"1"}}`, res.Cursor)
}

// A refused token is the connection's: needs-reauth. A control plane that
// predates the log says so instead.
func TestPlatformRefusals(t *testing.T) {
	t.Parallel()
	for _, code := range []connect.Code{connect.CodeUnauthenticated, connect.CodePermissionDenied} {
		r := newPlatformRig(t)
		r.log.refuse = code
		_, err := r.poll.Poll(context.Background(), triggers.PollRequest{Credential: staticCred{}, Config: verdicts()})
		var ce *httpaction.CredentialError
		require.ErrorAs(t, err, &ce, "code %v", code)
		assert.Equal(t, httpaction.CodeNeedsReauth, ce.Code)
		assert.Contains(t, ce.Message, "events:read")
		assert.Contains(t, ce.Message, "deploy:read")
	}
	r := newPlatformRig(t)
	r.log.refuse = connect.CodeUnimplemented
	_, err := r.poll.Poll(context.Background(), triggers.PollRequest{Credential: staticCred{}, Config: verdicts()})
	require.ErrorContains(t, err, "does not serve the platform event log yet")

	_, err = r.poll.Poll(context.Background(), triggers.PollRequest{Credential: staticCred{}, Config: core.IntegrationConfig{Events: []string{"github.push"}}})
	require.ErrorContains(t, err, "follows no event Reliant Cloud delivers")
}

// An event of a type this build's proto does not know (a newer control
// plane) is left out, never delivered untyped.
func TestPlatformUnknownTypeIsLeftOut(t *testing.T) {
	t.Parallel()
	got := reliantcloud.PlatformItems([]*pev1.PlatformEvent{
		{Id: "a", Type: "release.frobnicated"},
		{Id: "b", Type: reliantcloud.EventVulnerabilityFound},
		{Id: "c", Type: "gate.recorded", Payload: &pev1.PlatformEvent_GateRecorded{GateRecorded: &pev1.GateRecordedEvent{Gate: "e2e", Result: "pass"}}},
	})
	require.Len(t, got, 1)
	assert.Equal(t, "gate.recorded:c", got[0].ID)
	assert.Equal(t, "e2e", got[0].Attributes["gate"])
	assert.Equal(t, "pass", got[0].Attributes["result"])
}
