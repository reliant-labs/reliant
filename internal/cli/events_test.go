package cli

// Tests for `forge events list|tail|show` against a fake PlatformEventsService
// speaking Connect's JSON, through the real cloud.Client: paging by cursor, a
// --since window, the filters as sent, a tail that follows from the head and
// resumes after each page, an older control plane, a refusal naming the
// scopes, and a type this forge does not know.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
)

// fakeEventsServer is a PlatformEventsService over an in-memory log. A cursor
// is "c<seq>"; the page size is capped at maxPage so the paging paths run.
type fakeEventsServer struct {
	t       *testing.T
	mu      sync.Mutex
	events  []map[string]any // each carries "seq" (int), stripped on the wire
	maxPage int
	// fail, when set, answers the next calls with this status and Connect
	// code, decrementing failN (0: every call).
	failStatus int
	failCode   string
	failN      int
	requests   []wireListPlatformEventsRequest
}

func newFakeEventsServer(t *testing.T, events ...map[string]any) (*fakeEventsServer, eventsTarget) {
	t.Helper()
	f := &fakeEventsServer{t: t, maxPage: 2}
	for _, ev := range events {
		f.add(ev)
	}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	client := cloud.NewClient(cloud.Endpoint{URL: srv.URL}, cloud.Credential{Token: "rlat_test"})
	return f, eventsTarget{Client: client, Endpoint: srv.URL, Project: "shop"}
}

// add appends ev to the log with the next seq and its cursor.
func (f *fakeEventsServer) add(ev map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	seq := len(f.events) + 1
	ev["seq"] = seq
	ev["cursor"] = fmt.Sprintf("c%d", seq)
	if ev["id"] == nil {
		ev["id"] = fmt.Sprintf("ev-%d", seq)
	}
	f.events = append(f.events, ev)
}

func (f *fakeEventsServer) lastRequests() []wireListPlatformEventsRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]wireListPlatformEventsRequest(nil), f.requests...)
}

func writeConnectError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": code, "message": msg})
}

func (f *fakeEventsServer) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failStatus != 0 {
		status, code := f.failStatus, f.failCode
		if f.failN > 0 {
			f.failN--
			if f.failN == 0 {
				f.failStatus = 0
			}
		}
		writeConnectError(w, status, code, "fake refusal")
		return
	}
	switch strings.TrimPrefix(r.URL.Path, "/") {
	case procListPlatformEvents:
		var req wireListPlatformEventsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			f.t.Errorf("decode request: %v", err)
		}
		f.requests = append(f.requests, req)
		after := 0
		if req.Cursor != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(req.Cursor, "c"))
			if err != nil || !strings.HasPrefix(req.Cursor, "c") {
				writeConnectError(w, http.StatusBadRequest, cloud.CodeInvalidArgument, "cursor is not one this service returned; start again from head_cursor")
				return
			}
			after = n
		}
		size := req.PageSize
		if size == 0 {
			size = 100
		}
		size = min(size, f.maxPage)
		var matched []map[string]any
		for _, ev := range f.events {
			if f.matches(ev, req) {
				matched = append(matched, ev)
			}
		}
		head := after
		if n := len(matched); n > 0 {
			head = max(head, matched[n-1]["seq"].(int))
		}
		resp := map[string]any{"nextCursor": req.Cursor, "headCursor": fmt.Sprintf("c%d", head)}
		var page []map[string]any
		more := false
		for _, ev := range matched {
			if ev["seq"].(int) <= after {
				continue
			}
			if len(page) == size {
				more = true
				break
			}
			page = append(page, ev)
		}
		wire := make([]map[string]any, 0, len(page))
		for _, ev := range page {
			out := map[string]any{}
			for k, v := range ev {
				if k != "seq" {
					out[k] = v
				}
			}
			wire = append(wire, out)
		}
		resp["events"] = wire
		resp["hasMore"] = more
		if n := len(page); n > 0 {
			resp["nextCursor"] = page[n-1]["cursor"]
		}
		_ = json.NewEncoder(w).Encode(resp)
	case procGetPlatformEvent:
		var req struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, ev := range f.events {
			if ev["id"] == req.ID {
				out := map[string]any{}
				for k, v := range ev {
					if k != "seq" {
						out[k] = v
					}
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"event": out})
				return
			}
		}
		writeConnectError(w, http.StatusNotFound, cloud.CodeNotFound, "no such event")
	default:
		writeConnectError(w, http.StatusNotFound, cloud.CodeUnimplemented, "no such procedure")
	}
}

// matches applies the request's filters the way the service does: AND across
// fields, OR within one, an empty field not filtering.
func (f *fakeEventsServer) matches(ev map[string]any, req wireListPlatformEventsRequest) bool {
	typ := ev["type"].(string)
	if len(req.Types) > 0 {
		ok := false
		for _, t := range req.Types {
			if fam, wild := strings.CutSuffix(t, ".*"); (wild && eventFamily(typ) == fam) || t == typ {
				ok = true
			}
		}
		if !ok {
			return false
		}
	}
	str := func(k string) string { s, _ := ev[k].(string); return s }
	in := func(v string, set []string) bool {
		if len(set) == 0 {
			return true
		}
		for _, s := range set {
			if s == v {
				return true
			}
		}
		return false
	}
	env := ""
	if e, ok := ev["environment"].(map[string]any); ok {
		env, _ = e["name"].(string)
	}
	eligible, _ := ev["agentEligible"].(bool)
	return in(str("project"), req.Projects) && in(env, req.Environments) && in(str("workload"), req.Workloads) &&
		(eligible || req.IncludeIneligible)
}

// testEvent is an eligible event of typ in shop's prod, recorded at.
func testEvent(typ string, at time.Time, payload map[string]any) map[string]any {
	ev := map[string]any{
		"type": typ, "occurredAt": at.Format(time.RFC3339Nano), "recordedAt": at.Format(time.RFC3339Nano),
		"orgId": "org-1", "project": "shop", "environment": map[string]any{"id": "env-prod", "name": "prod", "kind": "persistent"},
		"workload": "api", "release": map[string]any{"id": "rel-1", "version": "v1.7.44", "commit": "abcdef0123456789"},
		"agentEligible": true,
	}
	if payload != nil {
		ev[payloadArmName(typ)] = payload
	}
	return ev
}

func TestEventsList_CursorPagesThroughTheLog(t *testing.T) {
	now := time.Now()
	var evs []map[string]any
	for i := range 7 {
		evs = append(evs, testEvent("gate.recorded", now.Add(time.Duration(i)*time.Minute), map[string]any{"gate": fmt.Sprintf("g%d", i), "result": "pass"}))
	}
	fake, target := newFakeEventsServer(t, evs...)
	var out bytes.Buffer
	err := runEventsList(context.Background(), target, eventsQuery{Projects: []string{"shop"}}, parseEventsSince("c1", now), 5, false, &out)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	text := out.String()
	for i := 1; i <= 5; i++ {
		if !strings.Contains(text, fmt.Sprintf("gate g%d pass on v1.7.44", i)) {
			t.Errorf("want gate g%d (the five after c1) in:\n%s", i, text)
		}
	}
	if strings.Contains(text, "gate g0 ") || strings.Contains(text, "gate g6 ") {
		t.Errorf("only the five events after c1 belong on the page:\n%s", text)
	}
	if !strings.Contains(text, "more: forge events list --since c6") {
		t.Errorf("a page that stopped at --limit with more behind it must say how to read on:\n%s", text)
	}
	var cursors []string
	for _, r := range fake.lastRequests() {
		cursors = append(cursors, r.Cursor)
	}
	if got, want := strings.Join(cursors, ","), "c1,c3,c5"; got != want {
		t.Errorf("cursors sent = %s, want %s (each page resumes at the last one's next_cursor)", got, want)
	}
}

func TestEventsList_WindowShowsTheNewestWithinIt(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	fake, target := newFakeEventsServer(t,
		testEvent("issue.new", now.Add(-3*time.Hour), map[string]any{"title": "too old"}),
		testEvent("issue.new", now.Add(-50*time.Minute), map[string]any{"title": "first"}),
		testEvent("issue.new", now.Add(-40*time.Minute), map[string]any{"title": "second"}),
		testEvent("issue.new", now.Add(-30*time.Minute), map[string]any{"title": "third", "futureField": "kept"}),
	)
	var out bytes.Buffer
	if err := runEventsList(context.Background(), target, eventsQuery{}, parseEventsSince("1h", now), 2, true, &out); err != nil {
		t.Fatalf("list: %v", err)
	}
	var doc struct {
		OK         bool             `json:"ok"`
		Events     []map[string]any `json:"events"`
		Omitted    int              `json:"omitted"`
		HeadCursor string           `json:"head_cursor"`
		NextCursor string           `json:"next_cursor"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatalf("decode: %v\n%s", err, out.String())
	}
	if !doc.OK || len(doc.Events) != 2 || doc.Omitted != 1 {
		t.Fatalf("want the newest 2 of the 3 events in the hour, 1 omitted; got ok=%v events=%d omitted=%d\n%s", doc.OK, len(doc.Events), doc.Omitted, out.String())
	}
	if doc.Events[0]["issueNew"].(map[string]any)["title"] != "second" || doc.Events[1]["issueNew"].(map[string]any)["title"] != "third" {
		t.Errorf("events = %v, want second then third (oldest first)", doc.Events)
	}
	if doc.Events[1]["issueNew"].(map[string]any)["futureField"] != "kept" {
		t.Errorf("an event must pass through as the control plane sent it, unknown fields included: %v", doc.Events[1])
	}
	if doc.NextCursor != "c4" || doc.HeadCursor != "c4" {
		t.Errorf("cursors = next %q head %q, want c4 (a follower resumes after the newest read)", doc.NextCursor, doc.HeadCursor)
	}
	if n := len(fake.lastRequests()); n != 2 {
		t.Errorf("%d reads, want 2 (the window is read forward, two events a page)", n)
	}
}

// The filters reach the server as the request's fields; the checkout's
// project is the default and --all-projects drops it; the CLI shows events
// automations may not see unless --eligible-only.
func TestEventsFilters_AsSent(t *testing.T) {
	target := eventsTarget{Project: "shop", OrgID: "org-from-project"}
	cases := []struct {
		name string
		f    eventsFilterFlags
		want wireListPlatformEventsRequest
	}{
		{"defaults", eventsFilterFlags{}, wireListPlatformEventsRequest{Projects: []string{"shop"}, IncludeIneligible: true, OrgID: "org-from-project"}},
		{"every filter", eventsFilterFlags{types: []string{"release.*", "issue.new"}, envs: []string{"prod"}, workloads: []string{"api"}, projects: []string{"a", "b"}, eligibleOnly: true, org: "org-2"},
			wireListPlatformEventsRequest{Types: []string{"release.*", "issue.new"}, Environments: []string{"prod"}, Workloads: []string{"api"}, Projects: []string{"a", "b"}, OrgID: "org-2"}},
		{"all projects", eventsFilterFlags{allProjects: true}, wireListPlatformEventsRequest{IncludeIneligible: true, OrgID: "org-from-project"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			q, err := tc.f.query(target)
			if err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(q.request("", 0))
			want, _ := json.Marshal(tc.want)
			if string(got) != string(want) {
				t.Errorf("request = %s, want %s", got, want)
			}
		})
	}
	for _, bad := range []eventsFilterFlags{{types: []string{"release"}}, {types: []string{"Release.*"}}, {allProjects: true, projects: []string{"a"}}} {
		if _, err := bad.query(target); exitCodeForError(err) != exitWrong {
			t.Errorf("%+v: want exit %d before any request, got %v", bad, exitWrong, err)
		}
	}
}

func TestEventsList_FiltersNarrowTheAnswer(t *testing.T) {
	now := time.Now()
	other := testEvent("release.promoted", now, map[string]any{"fromEnvironment": "staging"})
	other["environment"] = map[string]any{"name": "staging"}
	ineligible := testEvent("alert.firing", now, map[string]any{"rule": "HighErrors", "severity": "critical"})
	ineligible["agentEligible"] = false
	_, target := newFakeEventsServer(t, testEvent("release.promoted", now, map[string]any{"fromEnvironment": "staging"}), other, ineligible)
	var out bytes.Buffer
	if err := runEventsList(context.Background(), target, eventsQuery{Types: []string{"release.*"}, Environments: []string{"prod"}, IncludeIneligible: true}, parseEventsSince("1h", now), 10, false, &out); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(out.String(), "\n"); lines != 1 || !strings.Contains(out.String(), "v1.7.44 promoted from staging") {
		t.Errorf("want only prod's promotion:\n%s", out.String())
	}
	out.Reset()
	if err := runEventsList(context.Background(), target, eventsQuery{Types: []string{"alert.*"}, IncludeIneligible: true}, parseEventsSince("1h", now), 10, false, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[not for automations]") {
		t.Errorf("an event an env's forge.AgentEvents keeps from automations is shown and marked:\n%s", out.String())
	}
	out.Reset()
	if err := runEventsList(context.Background(), target, eventsQuery{Types: []string{"test_run.*"}}, parseEventsSince("1h", now), 10, false, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no events since 1h (type test_run.*)") || !strings.Contains(out.String(), "test_run.* needs tests:read") {
		t.Errorf("an empty answer names its filters and the scope a left-out family needs:\n%s", out.String())
	}
}

func TestEventsList_RefusalsAreExplained(t *testing.T) {
	cases := []struct {
		name     string
		status   int
		code     string
		since    string
		types    []string
		wantExit int
		want     string
	}{
		{"older control plane", http.StatusNotFound, cloud.CodeUnimplemented, "24h", nil, exitUndetermined, eventsNotRecordedMsg},
		{"older control plane, bare 404", http.StatusNotFound, "", "24h", nil, exitUndetermined, eventsNotRecordedMsg},
		{"no family readable", http.StatusForbidden, cloud.CodePermissionDenied, "24h", []string{"issue.*", "vulnerability.scan_completed"}, exitUndetermined, "issue.* needs obs:read; vulnerability.* needs vuln:read"},
		{"a cursor it never returned", http.StatusBadRequest, cloud.CodeInvalidArgument, "nonsense", nil, exitWrong, `--since "nonsense" is neither a time`},
		{"unavailable", http.StatusServiceUnavailable, cloud.CodeUnavailable, "24h", nil, exitUndetermined, "fake refusal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, target := newFakeEventsServer(t)
			fake.failStatus, fake.failCode = tc.status, tc.code
			err := runEventsList(context.Background(), target, eventsQuery{Types: tc.types}, parseEventsSince(tc.since, time.Now()), 10, false, &bytes.Buffer{})
			if exitCodeForError(err) != tc.wantExit || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v (exit %d), want exit %d mentioning %q", err, exitCodeForError(err), tc.wantExit, tc.want)
			}
		})
	}
}

func TestEventsList_UnknownTypeIsPrintedGenerically(t *testing.T) {
	now := time.Now()
	ev := testEvent("spend.threshold_crossed", now, map[string]any{"percent": 90})
	ev["subject"] = map[string]any{"kind": "budget", "id": "b1", "label": "monthly budget 90%"}
	_, target := newFakeEventsServer(t, ev)
	var out bytes.Buffer
	if err := runEventsList(context.Background(), target, eventsQuery{}, parseEventsSince("1h", now), 10, false, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "spend.threshold_crossed") || !strings.Contains(out.String(), "monthly budget 90%") {
		t.Errorf("a type this forge does not know is listed with its subject:\n%s", out.String())
	}
}

func TestEventSummary_PerFamily(t *testing.T) {
	cov, delta := 81.25, -1.5
	cases := []struct {
		typ     string
		payload map[string]any
		want    string
	}{
		{"release.cut", map[string]any{"gitRef": "main", "workloads": []string{"api", "web"}, "migrations": []string{"0007"}}, "v1.7.44 cut from main (2 artifacts, 1 migration)"},
		{"release.promoted", map[string]any{"fromEnvironment": "staging", "previousRelease": map[string]any{"version": "v1.7.43"}, "changedWorkloads": []string{"api"}}, "v1.7.44 promoted from staging (was v1.7.43); 1 changed"},
		{"release.rolled_back", map[string]any{"previousRelease": map[string]any{"version": "v1.7.45"}}, "rolled back to v1.7.44 (was v1.7.45)"},
		{"promotion.refused", map[string]any{"reasonCode": "gate_failed", "failingGates": []string{"e2e"}}, "v1.7.44 refused: gate_failed (e2e)"},
		{"release.health_verdict", map[string]any{"verdict": "fail", "failingCount": 2}, "v1.7.44 health verdict: fail, 2 failing"},
		{"release.health_verdict", map[string]any{"verdict": "inconclusive", "reasonCode": "low_traffic"}, "v1.7.44 health verdict: inconclusive (low_traffic)"},
		{"gate.recorded", map[string]any{"gate": "e2e", "result": "fail", "required": true}, "gate e2e fail on v1.7.44 (required)"},
		{"deploy.failed", map[string]any{"phase": "rollout", "error": "crashloop\nstack..."}, "deploy failed in rollout: crashloop …"},
		{"preview.created", map[string]any{"sourceEnvironment": "staging", "pullRequest": 42, "url": "https://pr-42.example.dev"}, "preview created from staging for PR #42 https://pr-42.example.dev"},
		{"preview.deleted", map[string]any{"reason": "expired"}, "preview deleted (expired)"},
		{"alert.firing", map[string]any{"rule": "HighErrorRate", "severity": "critical", "summary": "5% errors", "silenced": true}, "critical alert HighErrorRate firing: 5% errors (silenced)"},
		{"alert.resolved", map[string]any{"rule": "HighErrorRate"}, "alert HighErrorRate resolved"},
		{"issue.new", map[string]any{"title": "nil pointer in Charge"}, "new issue: nil pointer in Charge"},
		{"issue.regressed", map[string]any{"title": "boom", "regressedIn": "v1.7.44"}, "issue regressed in v1.7.44: boom"},
		{"issue.spiking", map[string]any{"title": "boom", "spikeFactor": 4.5}, "issue spiking x4.5: boom"},
		{"issue.resolved", map[string]any{"title": "boom", "resolvedBy": "ana"}, "issue resolved by ana: boom"},
		{"issue.assigned", map[string]any{"title": "boom", "assigneeName": "ana"}, "issue assigned to ana: boom"},
		{"test_run.recorded", map[string]any{"lane": "unit", "passed": 120, "failed": 0, "coverage": cov, "coverageDelta": delta, "pullRequest": 7}, "unit tests passed: 120 passed, 0 failed; coverage 81.2% (-1.5) on PR #7"},
		{"test_run.recorded", map[string]any{"lane": "e2e", "passed": 10, "failed": 2, "branch": "main"}, "e2e tests FAILED: 10 passed, 2 failed on main"},
		{"test.flake_detected", map[string]any{"testName": "TestCharge", "flakeRate": 0.25, "runs": 20}, "flaky test TestCharge (25% of 20 runs)"},
		{"vulnerability.scan_completed", map[string]any{"newBySeverity": map[string]any{"critical": 1, "high": 2}, "newKev": 1, "openTotal": 9}, "scan: new 1 critical, 2 high, 0 medium, 0 low (1 known exploited); 9 open"},
		{"sbom.recorded", map[string]any{"kind": "release", "artifact": "api", "components": 312}, "SBOM recorded for api (312 components)"},
		{"site_audit.completed", map[string]any{"frontend": "web", "status": "done", "seoScore": 91, "seoScoreDelta": -3, "a11yScore": 88, "newFindings": 2}, "site audit of web done: SEO 91 (-3), a11y 88; 2 new finding(s)"},
	}
	for _, tc := range cases {
		raw, _ := json.Marshal(testEvent(tc.typ, time.Now(), tc.payload))
		ev, err := decodePlatformEvent(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := eventSummary(ev); got != tc.want {
			t.Errorf("%s: summary = %q, want %q", tc.typ, got, tc.want)
		}
	}
}

func TestDecodePlatformEvent_FindsThePayloadArm(t *testing.T) {
	if got := payloadArmName("test_run.recorded"); got != "testRunRecorded" {
		t.Errorf("payloadArmName = %q", got)
	}
	// An arm not named after its type is still found: the one key the
	// envelope does not name.
	ev, err := decodePlatformEvent(json.RawMessage(`{"id":"e1","type":"issue.new","agentEligible":true,"issue":{"title":"x"}}`))
	if err != nil || ev.PayloadArm != "issue" || string(ev.Payload) != `{"title":"x"}` {
		t.Errorf("arm = %q payload = %s err = %v", ev.PayloadArm, ev.Payload, err)
	}
}

// tailHarness runs a tail whose waits are steps: each wait records its
// duration and runs the next scripted action (adding events, failing the
// next call) instead of sleeping.
func runTailScript(t *testing.T, fake *fakeEventsServer, target eventsTarget, o eventsTailOptions, steps ...func()) (stdout, stderr string, waits []time.Duration, err error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut bytes.Buffer
	o.Stdout, o.Stderr = &out, &errOut
	o.Wait = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(steps) == 0 {
			cancel()
			return ctx.Err()
		}
		steps[0]()
		steps = steps[1:]
		return nil
	}
	err = runEventsTail(ctx, target, eventsQuery{IncludeIneligible: true}, o)
	return out.String(), errOut.String(), waits, err
}

func TestEventsTail_FollowsFromTheHeadAndResumes(t *testing.T) {
	now := time.Now()
	fake, target := newFakeEventsServer(t,
		testEvent("issue.new", now, map[string]any{"title": "old one"}),
		testEvent("issue.new", now, map[string]any{"title": "old two"}),
	)
	add := func(title string) func() {
		return func() { fake.add(testEvent("issue.new", now, map[string]any{"title": title})) }
	}
	stdout, _, waits, err := runTailScript(t, fake, target, eventsTailOptions{JSON: true, Count: 4},
		func() {}, // a quiet poll: the backoff doubles
		add("new one"),
		func() { add("new two")(); add("new three")(); add("new four")() },
	)
	if err != nil {
		t.Fatalf("tail: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	var titles []string
	for _, l := range lines {
		var ev map[string]any
		if err := json.Unmarshal([]byte(l), &ev); err != nil {
			t.Fatalf("each line is one JSON event: %v\n%s", err, stdout)
		}
		titles = append(titles, ev["issueNew"].(map[string]any)["title"].(string))
	}
	if got, want := strings.Join(titles, ","), "new one,new two,new three,new four"; got != want {
		t.Errorf("printed %s, want %s: from the head (nothing replayed), each event once, stopping at --count", got, want)
	}
	reqs := fake.lastRequests()
	if reqs[0].Cursor != "" || reqs[0].PageSize != 1 {
		t.Errorf("first read = %+v, want the cheap head read (no cursor, page_size 1)", reqs[0])
	}
	var cursors []string
	for _, r := range reqs[1:] {
		cursors = append(cursors, r.Cursor)
	}
	// head c2; quiet; c2 again; event 3 lands → c3; three land, two a page.
	if got, want := strings.Join(cursors, ","), "c2,c2,c2,c3,c5"; got != want {
		t.Errorf("cursors = %s, want %s (each poll resumes after the last event read)", got, want)
	}
	if got, want := fmt.Sprint(waits), fmt.Sprint([]time.Duration{time.Second, 2 * time.Second, time.Second}); got != want {
		t.Errorf("waits = %s, want %s (doubling while quiet, back to the minimum once an event lands, none while has_more)", got, want)
	}
}

func TestEventsTail_WaitsOutAnUnreachableControlPlane(t *testing.T) {
	now := time.Now()
	fake, target := newFakeEventsServer(t)
	stdout, stderr, _, err := runTailScript(t, fake, target, eventsTailOptions{Count: 1},
		func() {
			fake.mu.Lock()
			fake.failStatus, fake.failCode, fake.failN = http.StatusServiceUnavailable, cloud.CodeUnavailable, 1
			fake.mu.Unlock()
		},
		func() {
			fake.add(testEvent("alert.firing", now, map[string]any{"rule": "Down", "severity": "critical"}))
		},
	)
	if err != nil {
		t.Fatalf("a brief outage is waited out: %v", err)
	}
	if !strings.Contains(stdout, "critical alert Down firing") {
		t.Errorf("the event after the outage is printed:\n%s", stdout)
	}
	if !strings.Contains(stderr, "retrying") || !strings.Contains(stderr, "again") {
		t.Errorf("the outage and the recovery are noted on stderr:\n%s", stderr)
	}
}

func TestEventsTail_StopsOnARefusal(t *testing.T) {
	fake, target := newFakeEventsServer(t)
	fake.failStatus, fake.failCode = http.StatusNotFound, cloud.CodeUnimplemented
	_, _, _, err := runTailScript(t, fake, target, eventsTailOptions{})
	if exitCodeForError(err) != exitUndetermined || !strings.Contains(err.Error(), eventsNotRecordedMsg) {
		t.Errorf("err = %v, want exit %d: %s", err, exitUndetermined, eventsNotRecordedMsg)
	}
}

func TestEventsShow(t *testing.T) {
	now := time.Now()
	ev := testEvent("release.health_verdict", now, map[string]any{"verdict": "fail", "failingCount": 1})
	ev["id"] = "11111111-1111-1111-1111-111111111111"
	ev["actor"] = map[string]any{"kind": "system", "name": "release-health"}
	_, target := newFakeEventsServer(t, ev)

	var out bytes.Buffer
	if err := runEventsShow(context.Background(), target, "11111111-1111-1111-1111-111111111111", "", false, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"release.health_verdict", "v1.7.44 health verdict: fail, 1 failing", "prod (persistent)", "system release-health", "payload (releaseHealthVerdict)", `"verdict": "fail"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show is missing %q:\n%s", want, out.String())
		}
	}
	out.Reset()
	if err := runEventsShow(context.Background(), target, "11111111-1111-1111-1111-111111111111", "", true, &out); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		OK    bool           `json:"ok"`
		Event map[string]any `json:"event"`
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil || !doc.OK || doc.Event["type"] != "release.health_verdict" {
		t.Errorf("show --json = %s (%v)", out.String(), err)
	}
	if err := runEventsShow(context.Background(), target, "22222222-2222-2222-2222-222222222222", "", false, &bytes.Buffer{}); exitCodeForError(err) != exitWrong {
		t.Errorf("an event this credential cannot read exits %d, got %v", exitWrong, err)
	}
}

// The verbs are wired: flags parse, the target seam is used, and list --json
// writes one document even when it fails.
func TestEventsCmd_Wiring(t *testing.T) {
	now := time.Now()
	fake, target := newFakeEventsServer(t, testEvent("release.cut", now, map[string]any{"gitRef": "main"}))
	prev := resolveEventsTarget
	resolveEventsTarget = func(context.Context, string, string, string) (eventsTarget, error) { return target, nil }
	t.Cleanup(func() { resolveEventsTarget = prev })

	run := func(args ...string) (string, error) {
		cmd := newEventsCmd()
		var out bytes.Buffer
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(context.Background())
		return out.String(), err
	}
	out, err := run("list", "--type", "release.*,gate.*", "--env", "prod", "--workload", "api")
	if err != nil || !strings.Contains(out, "v1.7.44 cut from main") {
		t.Fatalf("list: %v\n%s", err, out)
	}
	req := fake.lastRequests()[0]
	if strings.Join(req.Types, ",") != "release.*,gate.*" || strings.Join(req.Projects, ",") != "shop" || strings.Join(req.Environments, ",") != "prod" {
		t.Errorf("request = %+v", req)
	}
	fake.failStatus, fake.failCode = http.StatusNotFound, cloud.CodeUnimplemented
	out, err = run("list", "--json")
	var doc struct {
		OK       bool   `json:"ok"`
		ExitCode int    `json:"exit_code"`
		Error    string `json:"error"`
	}
	if jerr := json.Unmarshal([]byte(out), &doc); jerr != nil || doc.OK || doc.ExitCode != exitUndetermined || !strings.Contains(doc.Error, eventsNotRecordedMsg) {
		t.Errorf("list --json on an older control plane = %s (err %v, decode %v)", out, err, jerr)
	}
}
