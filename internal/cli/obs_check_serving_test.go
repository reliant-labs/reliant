package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// quietReply is an open after window whose before window is too thin to
// compare against (9 requests, min_requests 50): no after window can judge it.
func quietReply() string {
	open := healthReply("RELEASE_VERDICT_INCONCLUSIVE", false, "", "")
	return strings.Replace(open, `"before":{"requests":"900",`, `"before":{"requests":"9",`, 1)
}

// silentReply is an open after window with no request telemetry at all.
func silentReply() string {
	open := healthReply("RELEASE_VERDICT_INCONCLUSIVE", false, "", "")
	return strings.Replace(open,
		`"services":[{"service":"api","before":{"requests":"900","errorRate":0.001,"p95Ms":100},"after":{"requests":"1000","errorRate":0.05,"p95Ms":110},"versionShare":1}],`,
		`"services":[],`, 1)
}

// servingStub answers the serving check with states in turn (the last
// repeats) and counts the calls.
type servingStub struct {
	states []string
	calls  int
	subs   []releasehealth.Subject
}

func (s *servingStub) check(_ context.Context, _ string, sub releasehealth.Subject) obsCheckServing {
	state := s.states[min(s.calls, len(s.states)-1)]
	s.calls++
	s.subs = append(s.subs, sub)
	out := obsCheckServing{Release: sub.Release, Targets: []obsCheckServingTarget{{Name: "web", Check: "release_marker", State: state, Detail: "web: " + state}}}
	out.settle()
	return out
}

// A quiet site's deploy: the after window can never be judged, so --wait
// does not wait for it. It verifies the env serves the release and ends
// INCONCLUSIVE (exit 2, not proven good by traffic) with the reason the
// closed window would give, at once.
func TestObsCheckQuietReleaseIsNotWaitedFor(t *testing.T) {
	for _, tc := range []struct {
		name, reply, code string
	}{
		{"thin before window", quietReply(), releasehealth.ReasonThinBaseline},
		{"no request telemetry", silentReply(), releasehealth.ReasonNoRequestTelemetry},
	} {
		t.Run(tc.name, func(t *testing.T) {
			caller := &seqCaller{replies: map[string][]string{procHealth: {tc.reply}}}
			stub := &servingStub{states: []string{servingOK}}
			env := newObsCheckHarness()
			env.serving = stub.check
			out, errOut, err := env.run(t, cloudFacts(), caller, nil, "check", "prod", "--wait", "--json")
			if exitCodeForError(err) != exitUndetermined {
				t.Fatalf("exit = %d (%v)\n%s", exitCodeForError(err), err, errOut)
			}
			if env.sleeps != 0 || caller.n[procHealth] != 1 {
				t.Errorf("sleeps = %d health calls = %d: a window that can never be judged is not waited for", env.sleeps, caller.n[procHealth])
			}
			doc := decode(t, out)
			if doc["verdict"] != "INCONCLUSIVE" || doc["reason_code"] != tc.code || doc["unjudgeable"] != true {
				t.Errorf("verdict %v reason_code %v unjudgeable %v", doc["verdict"], doc["reason_code"], doc["unjudgeable"])
			}
			if !strings.Contains(doc["reason"].(string), "did not wait") {
				t.Errorf("reason = %v", doc["reason"])
			}
			serving, _ := doc["serving"].(map[string]any)
			if serving["state"] != servingOK || stub.calls != 1 || stub.subs[0].PromotionID != "promo-7" {
				t.Errorf("serving = %v (calls %d)", serving, stub.calls)
			}
		})
	}
}

func TestObsCheckQuietHeldReleaseExplainsTheHold(t *testing.T) {
	caller := &seqCaller{replies: map[string][]string{procHealth: {silentReply()}}}
	env := newObsCheckHarness()
	env.serving = func(_ context.Context, name string, sub releasehealth.Subject) obsCheckServing {
		return servingHeld(name, sub.Release, sub.PromotionID, wireRollout{Holds: []deploytarget.HostedHold{billingHold()}})
	}
	out, errOut, err := env.run(t, cloudFacts(), caller, nil, "check", "prod", "--wait", "--json")
	if exitCodeForError(err) != exitUndetermined || env.sleeps != 0 {
		t.Fatalf("held release: exit %d, %d sleeps, stderr %s", exitCodeForError(err), env.sleeps, errOut)
	}
	serving := decode(t, out)["serving"].(map[string]any)
	queued, _ := serving["queued"].(map[string]any)
	if serving["state"] != servingUnverified || queued["waiting_on"] != "billing" || queued["promotion_id"] != "promo-7" {
		t.Fatalf("serving = %v", serving)
	}
}

// Without --wait the same window says what its close will say, not
// window_open: "check again" cannot change it.
func TestObsCheckQuietReleaseWithoutWait(t *testing.T) {
	caller := &seqCaller{replies: map[string][]string{procHealth: {quietReply()}}}
	env := newObsCheckHarness()
	out, _, err := env.run(t, cloudFacts(), caller, nil, "check", "prod", "--json")
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("exit = %d (%v)", exitCodeForError(err), err)
	}
	if doc := decode(t, out); doc["reason_code"] != releasehealth.ReasonThinBaseline || doc["serving"] != nil {
		t.Errorf("reason_code %v serving %v (no serving check is configured)", doc["reason_code"], doc["serving"])
	}
}

// A quiet release the env provably does not serve FAILS: exit 1, a
// release_not_served finding.
func TestObsCheckQuietReleaseNotServedFails(t *testing.T) {
	caller := &seqCaller{replies: map[string][]string{procHealth: {quietReply()}}}
	stub := &servingStub{states: []string{servingNot}}
	env := newObsCheckHarness()
	env.serving = stub.check
	out, _, err := env.run(t, cloudFacts(), caller, nil, "check", "prod", "--wait", "--json")
	if exitCodeForError(err) != exitWrong {
		t.Fatalf("exit = %d (%v)", exitCodeForError(err), err)
	}
	doc := decode(t, out)
	findings, _ := doc["findings"].([]any)
	if doc["verdict"] != "FAIL" || len(findings) != 1 || findings[0].(map[string]any)["code"] != findingReleaseNotServed {
		t.Errorf("verdict %v findings %v", doc["verdict"], findings)
	}
	// --wait re-checks a not_serving answer for the settle window first.
	if want := int(obsCheckServingSettle/obsCheckServingEvery) - 1; stub.calls != want+1 {
		t.Errorf("serving checks = %d, want %d", stub.calls, want+1)
	}
}

// A check that is not serving yet is asked again under --wait, and the
// answer that settles is the one reported.
func TestObsCheckServingSettles(t *testing.T) {
	caller := &seqCaller{replies: map[string][]string{procHealth: {quietReply()}}}
	stub := &servingStub{states: []string{servingUnverified, servingOK}}
	env := newObsCheckHarness()
	env.serving = stub.check
	out, _, err := env.run(t, cloudFacts(), caller, nil, "check", "prod", "--wait", "--json")
	if exitCodeForError(err) != exitUndetermined {
		t.Fatalf("exit = %d (%v)", exitCodeForError(err), err)
	}
	if serving, _ := decode(t, out)["serving"].(map[string]any); serving["state"] != servingOK || stub.calls != 2 || env.sleeps != 1 {
		t.Errorf("serving %v calls %d sleeps %d", serving, stub.calls, env.sleeps)
	}
}

// A judgeable release is not touched: it waits for its window and runs no
// serving check.
func TestObsCheckJudgeableReleaseStillWaits(t *testing.T) {
	open := healthReply("RELEASE_VERDICT_INCONCLUSIVE", false, "", "")
	done := healthReply("RELEASE_VERDICT_PASS", true, "", "")
	caller := &seqCaller{replies: map[string][]string{procHealth: {open, done}}}
	stub := &servingStub{states: []string{servingOK}}
	env := newObsCheckHarness()
	env.serving = stub.check
	out, _, err := env.run(t, cloudFacts(), caller, nil, "check", "prod", "--wait", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if doc := decode(t, out); doc["verdict"] != "PASS" || env.sleeps != 1 || stub.calls != 0 || doc["unjudgeable"] != nil {
		t.Errorf("verdict %v sleeps %d serving calls %d", doc["verdict"], env.sleeps, stub.calls)
	}
}

func TestServingTargetOfRollout(t *testing.T) {
	const pin, other = "sha256:aaaaaaaaaaaaaaaa", "sha256:bbbbbbbbbbbbbbbb"
	for _, tc := range []struct {
		phase, observed, want string
	}{
		{wireRolloutPhaseStabilizing, pin, servingOK},
		{wireRolloutPhaseSucceeded, pin, servingOK},
		{wireRolloutPhaseSucceeded, other, servingNot},
		{wireRolloutPhaseDegraded, pin, servingNot},
		{wireRolloutPhaseProgressing, other, servingUnverified},
		{wireRolloutPhaseUnknown, "", servingUnverified},
	} {
		got := servingTargetOfRollout(wireWorkloadRollout{Name: "api", Phase: tc.phase, PinnedDigest: pin, ObservedDigest: tc.observed})
		if got.State != tc.want {
			t.Errorf("%s observing %s: %s, want %s (%s)", tc.phase, tc.observed, got.State, tc.want, got.Detail)
		}
	}
}

func TestServingSettle(t *testing.T) {
	s := obsCheckServing{Release: "v2", Targets: []obsCheckServingTarget{
		{Name: "web", Check: "release_marker", State: servingOK},
		{Name: "api", Check: "rollout", State: servingUnverified, Detail: "rolling out"},
	}}
	s.settle()
	if s.State != servingUnverified || !strings.Contains(s.Detail, "api (rollout): rolling out") {
		t.Errorf("%s: %s", s.State, s.Detail)
	}
	s.Targets[1].State = servingNot
	s.settle()
	if s.State != servingNot {
		t.Errorf("a target not serving: %s", s.State)
	}
	empty := obsCheckServing{Release: "v2"}
	if empty.settle(); empty.State != servingUnverified {
		t.Errorf("nothing observed is not serving: %s", empty.State)
	}
}

func TestCheckSiteRoot(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cache-Control") != "no-cache" {
			t.Errorf("the root is read past caches: %q", r.Header.Get("Cache-Control"))
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	old := siteRootClient
	siteRootClient = srv.Client()
	t.Cleanup(func() { siteRootClient = old })
	if got := checkSiteRoot(context.Background(), "web", srv.URL); got.State != servingOK {
		t.Errorf("200: %s %s", got.State, got.Detail)
	}
	status = http.StatusServiceUnavailable
	if got := checkSiteRoot(context.Background(), "web", srv.URL); got.State != servingNot {
		t.Errorf("503: %s %s", got.State, got.Detail)
	}
	srv.Close()
	if got := checkSiteRoot(context.Background(), "web", srv.URL); got.State != servingUnverified {
		t.Errorf("no answer: %s %s", got.State, got.Detail)
	}
}

func TestStaticSitesOnly(t *testing.T) {
	site := hostedTier{Name: "web", Kind: hostedTierFrontend}
	for _, tc := range []struct {
		tiers []hostedTier
		want  bool
	}{
		{nil, false},
		{[]hostedTier{site}, true},
		{[]hostedTier{site, {Name: "docs", Kind: hostedTierFrontend}}, true},
		{[]hostedTier{site, {Name: "api", Kind: hostedTierWorkload}}, false},
		{[]hostedTier{site, {Name: "db", Kind: hostedTierDatabase}}, false},
	} {
		if got := staticSitesOnly(tc.tiers); got != tc.want {
			t.Errorf("%v: %v, want %v", tc.tiers, got, tc.want)
		}
	}
}
