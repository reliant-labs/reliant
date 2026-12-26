package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// fakeFreezeControlPlane is a FAKE of control-plane's deploy-freeze handlers
// (control-plane C2, C3) over Connect JSON, in front of fakeDeployService for
// everything else. The request and response fields are the proto's, spelled
// literally (environmentId, freezeIds, includeEnded, freezeOverrideReason,
// eligibleAt …), so a typo in forge's wire structs fails the test rather than
// moving with it. It judges with the server's rules: setting and lifting are
// a person's acts (a machine credential is PermissionDenied), a span is at
// most 31 days, an id must be a standing freeze, and Promote refuses
// deploy_frozen while a freeze holds unless freezeOverrideReason is given.
type fakeFreezeControlPlane struct {
	inner *fakeDeployService

	mu sync.Mutex
	// features is GetCapabilities.bundleDocumentFeatures; nil serves no
	// GetCapabilities at all (a control plane that predates it).
	features []string
	// machine makes every caller a machine credential.
	machine  bool
	declared map[string]any
	freezes  map[string][]release.DeployFreeze // env id → oldest first
	seq      int
	// soakEligibleAt, when set, refuses every promote promotion_soak_pending.
	soakEligibleAt time.Time
	bodies         map[string][]map[string]any // procedure → request bodies
}

func newFakeFreezeControlPlane(envs map[string]string, features ...string) *fakeFreezeControlPlane {
	return &fakeFreezeControlPlane{inner: newFakeDeployService(envs), features: features, freezes: map[string][]release.DeployFreeze{}, bodies: map[string][]map[string]any{}}
}

func (f *fakeFreezeControlPlane) last(proc string) map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	bs := f.bodies[proc]
	if len(bs) == 0 {
		return nil
	}
	return bs[len(bs)-1]
}

func (f *fakeFreezeControlPlane) count(proc string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.bodies[proc])
}

func wireFreeze(fr release.DeployFreeze) map[string]any {
	out := map[string]any{"id": fr.ID, "environmentId": fr.Env, "startsAt": fr.StartsAt, "endsAt": fr.EndsAt, "reason": fr.Reason, "setByUserId": "usr_ana", "setAt": fr.SetAt}
	if fr.SetBy.Actor != "" {
		out["setByActor"] = fr.SetBy.Actor
	}
	if fr.Lift != nil {
		out["lift"] = map[string]any{"reason": fr.Lift.Reason, "liftedByUserId": "usr_bo", "liftedAt": fr.Lift.At}
	}
	return out
}

func wirePeriods(ps []release.FreezePeriod) []map[string]any {
	out := []map[string]any{}
	for _, p := range ps {
		m := map[string]any{"reason": p.Reason, "startsAt": p.Start, "endsAt": p.End}
		if p.FreezeID != "" {
			m["freezeId"] = p.FreezeID
		}
		if p.Window != "" {
			m["window"] = p.Window
		}
		out = append(out, m)
	}
	return out
}

func (f *fakeFreezeControlPlane) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	proc := strings.TrimPrefix(r.URL.Path, "/")
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	r.Body = io.NopCloser(strings.NewReader(string(raw)))
	if f.serve(w, proc, body) {
		return
	}
	f.inner.ServeHTTP(w, r)
}

// serve answers what this fake models, under its lock, and reports whether
// it did; everything else is fakeDeployService's.
func (f *fakeFreezeControlPlane) serve(w http.ResponseWriter, proc string, body map[string]any) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies[proc] = append(f.bodies[proc], body)
	str := func(k string) string { s, _ := body[k].(string); return s }
	now := time.Now().UTC()
	envID := str("environmentId")
	standing := func() []release.DeployFreeze { return release.StandingDeployFreezes(f.freezes[envID], now) }
	reply := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch proc {
	case procDeployCapabilities:
		if f.features == nil {
			connectErr(w, http.StatusNotFound, "unimplemented", "no such procedure")
			return true
		}
		reply(map[string]any{"bundleDocumentFeatures": f.features})
		return true
	case procSetDeployFreeze, procLiftDeployFreeze, procListDeployFreezes:
		if !slices.Contains(f.features, release.CapabilityEnforcesDeployFreeze) {
			connectErr(w, http.StatusNotFound, "unimplemented", "no such procedure")
			return true
		}
		f.serveFreeze(w, proc, body, envID, standing, now, reply)
		return true
	case procPromote:
		if f.soakEligibleAt.After(now) {
			f.refuse(w, reasonPromotionSoakPending, fmt.Sprintf("v2 has run on staging for 10m0s of 1h; eligible at %s", f.soakEligibleAt.Format(time.RFC3339)), map[string]any{"eligibleAt": f.soakEligibleAt})
			return true
		}
		if active := release.FreezesInForce(nil, standing(), now); len(active) > 0 && strings.TrimSpace(str("freezeOverrideReason")) == "" {
			clears := release.FreezeClearsAt(nil, standing(), now)
			f.refuse(w, reasonDeployFrozen, fmt.Sprintf("prod is frozen until %s by %s", clears.Format(time.RFC3339), describeFreezes(active)),
				map[string]any{"eligibleAt": clears, "freezes": wirePeriods(active)})
			return true
		}
	}
	return false
}

func (f *fakeFreezeControlPlane) serveFreeze(w http.ResponseWriter, proc string, body map[string]any, envID string, standing func() []release.DeployFreeze, now time.Time, reply func(any)) {
	str := func(k string) string { s, _ := body[k].(string); return s }
	if proc != procListDeployFreezes && f.machine {
		connectErr(w, http.StatusForbidden, "permission_denied", "Setting a deploy freeze is a person's act, recorded with their reason: a machine credential or an agent never does it")
		return
	}
	switch proc {
	case procSetDeployFreeze:
		start := now
		if s := str("startsAt"); s != "" {
			start, _ = time.Parse(time.RFC3339Nano, s)
		}
		end, _ := time.Parse(time.RFC3339Nano, str("endsAt"))
		if end.Sub(start) > 31*24*time.Hour {
			connectErr(w, http.StatusBadRequest, "invalid_argument", "a deploy freeze lasts at most 31 days")
			return
		}
		f.seq++
		fr := release.DeployFreeze{ID: fmt.Sprintf("frz_%d", f.seq), Env: envID, StartsAt: start, EndsAt: end, Reason: str("reason"), SetBy: release.Actor{Actor: str("setByActor")}, SetAt: now}
		f.freezes[envID] = append(f.freezes[envID], fr)
		reply(map[string]any{"freeze": wireFreeze(fr)})
	case procLiftDeployFreeze:
		var ids []string
		named, _ := body["freezeIds"].([]any)
		for _, id := range named {
			ids = append(ids, id.(string))
		}
		lifted := []map[string]any{}
		for i, fr := range f.freezes[envID] {
			if !fr.Standing(now) || (body["all"] != true && !slices.Contains(ids, fr.ID)) {
				continue
			}
			f.freezes[envID][i].Lift = &release.DeployFreezeLift{Reason: str("reason"), At: now}
			lifted = append(lifted, wireFreeze(f.freezes[envID][i]))
		}
		if body["all"] != true && len(lifted) != len(ids) {
			connectErr(w, http.StatusNotFound, "not_found", "deploy freeze "+strings.Join(ids, ", ")+" is not a standing freeze of prod")
			return
		}
		reply(map[string]any{"lifted": lifted})
	case procListDeployFreezes:
		list := standing()
		if body["includeEnded"] == true {
			list = f.freezes[envID]
		}
		wire := []map[string]any{}
		for _, fr := range list {
			wire = append(wire, wireFreeze(fr))
		}
		resp := map[string]any{"freezes": wire, "active": wirePeriods(release.FreezesInForce(nil, standing(), now)), "now": now}
		if f.declared != nil {
			resp["declared"] = f.declared
		}
		if clears := release.FreezeClearsAt(nil, standing(), now); !clears.IsZero() {
			resp["clearsAt"] = clears
		}
		reply(resp)
	}
}

// refuse answers a Promote the way control-plane's promoteError does:
// FailedPrecondition, the reason header, and a DeployPromoteRefusal detail.
func (f *fakeFreezeControlPlane) refuse(w http.ResponseWriter, reason, detail string, extra map[string]any) {
	refusal := map[string]any{"reason": reason, "detail": detail}
	for k, v := range extra {
		refusal[k] = v
	}
	debug, _ := json.Marshal(refusal)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set(cloud.ReasonHeader, reason)
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": "failed_precondition", "message": detail,
		"details": []map[string]any{{"type": promoteRefusalType, "value": "cHJvdG8", "debug": json.RawMessage(debug)}}})
}

func newFreezeTestStore(t *testing.T, fake *fakeFreezeControlPlane) *hostedStore {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	ep := cloud.Endpoint{Env: "prod", URL: srv.URL, TokenEnv: "T"}
	l := hostedLedger(cloud.NewClient(ep, cloud.Credential{Token: "rlat_test"}), srv.URL, "acme", deploytarget.HostedEnvPersistent)
	return l.Bindings.(*hostedStore)
}

var enforcesFreezes = []string{release.CapabilityEnforcesDeployFreeze}

// `forge env freeze set|lift|show` against a control plane that holds
// freezes: each verb is its rpc, with the proto's field names, and what the
// control plane answers is what forge reports.
func TestHostedFreezes_SetShowLiftOnAControlPlaneThatHoldsThem(t *testing.T) {
	ctx := context.Background()
	fake := newFakeFreezeControlPlane(map[string]string{"prod": "env-prod-id"}, enforcesFreezes...)
	s := newFreezeTestStore(t, fake)
	ledger := envLedger{Bindings: s, Hosted: true}

	store, err := freezeStoreOf(ctx, "prod", ledger, "forge env freeze set")
	if err != nil {
		t.Fatalf("a control plane that advertises %s is a freeze store: %v", release.CapabilityEnforcesDeployFreeze, err)
	}
	now := time.Now().UTC()
	set, err := store.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now.Add(-time.Second), EndsAt: now.Add(2 * time.Hour), Reason: "incident 77", SetBy: release.Actor{Actor: "pager"}})
	if err != nil {
		t.Fatal(err)
	}
	req := fake.last(procSetDeployFreeze)
	if req["environmentId"] != "env-prod-id" || req["reason"] != "incident 77" || req["setByActor"] != "pager" || req["endsAt"] == nil {
		t.Errorf("SetDeployFreeze request = %v", req)
	}
	if _, sent := req["startsAt"]; sent {
		t.Errorf("a freeze starting now leaves its start to the control plane's clock: %v", req)
	}
	if set.ID != "frz_1" || set.Env != "prod" || set.Reason != "incident 77" || set.SetBy.User != "usr_ana" || set.SetBy.Actor != "pager" {
		t.Errorf("set = %+v", set)
	}
	later, err := store.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now.Add(24 * time.Hour), EndsAt: now.Add(26 * time.Hour), Reason: "release night"})
	if err != nil {
		t.Fatal(err)
	}
	if fake.last(procSetDeployFreeze)["startsAt"] == nil {
		t.Error("a freeze starting later sends its start")
	}

	// show: the control plane's own judgement, in the show document.
	fake.declared = map[string]any{"mode": "enforce", "allowRollback": true, "override": "reason",
		"windows": []any{map[string]any{"name": "weekend", "reason": "no weekend deploys", "timezone": "UTC", "weeklyStart": "Fri 18:00", "weeklyEnd": "Mon 08:00"}}}
	doc, err := hostedFreezeShow(ctx, freezeShowDocument{Schema: freezeShowSchema, Env: "prod"}, ledger, nil, false, now)
	if err != nil {
		t.Fatal(err)
	}
	if doc.JudgedBy != "control_plane" || !doc.Frozen || doc.ClearsAt == nil || len(doc.InForce) != 1 || doc.InForce[0].FreezeID != "frz_1" {
		t.Errorf("show = %+v; want frozen by frz_1, judged by the control plane", doc)
	}
	if len(doc.AdHoc) != 2 || len(doc.Windows) != 1 || doc.Windows[0].WeeklyStart != "Fri 18:00" || doc.Mode != "enforce" || doc.Override != "reason" {
		t.Errorf("show = %+v; want both standing freezes and the recorded window", doc)
	}
	var out strings.Builder
	renderFreezeShow(&out, doc)
	for _, want := range []string{"prod is FROZEN until", "ad-hoc freeze frz_1", "judged by control plane", "window    weekend: Fri 18:00 – Mon 08:00 weekly UTC"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("show output lacks %q:\n%s", want, out.String())
		}
	}

	// lift by id, then --all; the lifts are the control plane's.
	lifted, err := store.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{IDs: []string{set.ID}, Reason: "resolved"})
	if err != nil || len(lifted) != 1 || lifted[0].Lift == nil || lifted[0].Lift.By.User != "usr_bo" {
		t.Fatalf("lift = %+v, %v", lifted, err)
	}
	if req := fake.last(procLiftDeployFreeze); req["reason"] != "resolved" || req["all"] != nil || fmt.Sprint(req["freezeIds"]) != "[frz_1]" {
		t.Errorf("LiftDeployFreeze request = %v", req)
	}
	var ec exitCodeError
	if _, err := store.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{IDs: []string{set.ID}, Reason: "again"}); !errors.As(err, &ec) || ec.code != exitWrong || !strings.Contains(err.Error(), "not a standing freeze") {
		t.Errorf("lifting a lifted freeze = %v; want exit 1 with the control plane's sentence", err)
	}
	if lifted, err = store.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{All: true, Reason: "all clear"}); err != nil || len(lifted) != 1 || lifted[0].ID != later.ID {
		t.Fatalf("lift --all = %+v, %v", lifted, err)
	}
	if _, err := store.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{All: true, Reason: "x"}); !errors.As(err, &ec) || ec.code != exitWrong {
		t.Errorf("--all with nothing standing = %v; want exit 1 as on the machine ledger", err)
	}

	// show --all asks for the ended ones too.
	all, err := store.DeployFreezes(ctx, "prod", true)
	if err != nil || len(all) != 2 || !all[0].Lifted() {
		t.Errorf("every freeze = %+v, %v", all, err)
	}
	if fake.last(procListDeployFreezes)["includeEnded"] != true {
		t.Errorf("--all sends includeEnded: %v", fake.last(procListDeployFreezes))
	}
	if n := fake.count(procDeployCapabilities); n != 1 {
		t.Errorf("GetCapabilities asked %d times; want once per process", n)
	}
}

// A control plane that does not advertise the capability (or predates
// GetCapabilities) is never sent a freeze: the verbs and the override name
// what it must advertise, and show says the freezes are not held there.
func TestHostedFreezes_RefusedWhereTheControlPlaneDoesNotHoldThem(t *testing.T) {
	ctx := context.Background()
	for name, features := range map[string][]string{"no capability": {"something-else"}, "no GetCapabilities": nil} {
		fake := newFakeFreezeControlPlane(map[string]string{"prod": "env-prod-id"}, features...)
		s := newFreezeTestStore(t, fake)
		ledger := envLedger{Bindings: s, Hosted: true}
		var ec exitCodeError
		if _, err := freezeStoreOf(ctx, "prod", ledger, "forge env freeze set"); !errors.As(err, &ec) || ec.code != exitWrong || !strings.Contains(err.Error(), release.CapabilityEnforcesDeployFreeze) {
			t.Errorf("%s: freeze set = %v", name, err)
		}
		// The store refuses too, should anything reach it directly.
		if _, err := s.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", EndsAt: time.Now().Add(time.Hour), Reason: "r"}); !errors.As(err, &ec) {
			t.Errorf("%s: store set = %v", name, err)
		}
		_, err := checkPromotionPolicy(ctx, io.Discard, t.TempDir(), ledger, promotionCheckInput{Env: "prod", Version: "v3", OverrideFreeze: "sev1", getenv: noEnv})
		if !errors.As(err, &ec) || !strings.Contains(err.Error(), release.CapabilityEnforcesDeployFreeze) {
			t.Errorf("%s: --override-freeze = %v", name, err)
		}
		doc, err := hostedFreezeShow(ctx, freezeShowDocument{Env: "prod", Windows: []release.ShapeFreezeWindow{}}, ledger, nil, false, time.Now())
		if err != nil || doc.AdHoc != nil || doc.JudgedBy != "control_plane" || !strings.Contains(doc.Note, "does not advertise") {
			t.Errorf("%s: show = %+v, %v; want ad-hoc unknown and a note", name, doc, err)
		}
		for _, proc := range []string{procSetDeployFreeze, procLiftDeployFreeze, procListDeployFreezes} {
			if fake.count(proc) != 0 {
				t.Errorf("%s: %s was called", name, proc)
			}
		}
	}
	// A control plane that cannot say what it enforces is not "does not".
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		connectErr(w, http.StatusServiceUnavailable, "unavailable", "down")
	}))
	t.Cleanup(srv.Close)
	down := hostedLedger(cloud.NewClient(cloud.Endpoint{Env: "prod", URL: srv.URL, TokenEnv: "T"}, cloud.Credential{Token: "rlat_test"}), srv.URL, "acme", deploytarget.HostedEnvPersistent)
	if _, err := freezeStoreOf(ctx, "prod", down, "forge env freeze set"); exitCodeForError(err) != exitUndetermined {
		t.Errorf("an unreachable control plane = %v (exit %d); want exit 2", err, exitCodeForError(err))
	}
}

// The control plane refuses a machine credential's freeze act; forge says so
// with exit 9 and the control plane's own sentence. A span it will not take
// is exit 1.
func TestHostedFreezes_ControlPlaneRefusals(t *testing.T) {
	ctx := context.Background()
	fake := newFakeFreezeControlPlane(map[string]string{"prod": "env-prod-id"}, enforcesFreezes...)
	s := newFreezeTestStore(t, fake)
	if _, err := s.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", EndsAt: time.Now().Add(40 * 24 * time.Hour), Reason: "r"}); exitCodeForError(err) != exitWrong || !strings.Contains(err.Error(), "at most 31 days") {
		t.Errorf("an overlong freeze = %v (exit %d)", err, exitCodeForError(err))
	}
	fake.machine = true
	if _, err := s.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", EndsAt: time.Now().Add(time.Hour), Reason: "r"}); exitCodeForError(err) != exitNeedsHuman || !strings.Contains(err.Error(), "person's act") {
		t.Errorf("a machine credential's set = %v (exit %d); want exit 9", err, exitCodeForError(err))
	}
	if _, err := s.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{All: true, Reason: "r"}); exitCodeForError(err) != exitNeedsHuman {
		t.Errorf("a machine credential's lift = %v (exit %d); want exit 9", err, exitCodeForError(err))
	}
	// An env the control plane has never heard of has no freezes.
	if doc, err := s.deployFreezeState(ctx, "ghost", false); err != nil || len(doc.Freezes) != 0 {
		t.Errorf("unknown env = %+v, %v", doc, err)
	}
}

// A hosted promote into a frozen env: refused deploy_frozen (exit 4) with
// eligible_at and the freezes in force, in --json and in the message; a
// person's --override-freeze travels as freezeOverrideReason and is
// admitted; automation's is refused before anything is sent.
func TestHostedFreezes_PromoteRefusalAndOverride(t *testing.T) {
	ctx := context.Background()
	fake := newFakeFreezeControlPlane(map[string]string{"prod": "env-prod-id"}, enforcesFreezes...)
	s := newFreezeTestStore(t, fake)
	if _, err := s.Cut(ctx, ociRelease("v1", map[string]string{"api": sha("1")})); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	frz, err := s.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now, EndsAt: now.Add(3 * time.Hour), Reason: "incident 77"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.Append(ctx, release.Promotion{Env: "prod", Release: "v1", Kind: release.KindPromote}, appendGuard{})
	var refused *promoteRefusedError
	if !errors.As(err, &refused) || refused.Reason != reasonDeployFrozen || exitCodeForError(err) != exitRefused {
		t.Fatalf("promote into a frozen env = %v (exit %d); want deploy_frozen, exit 4", err, exitCodeForError(err))
	}
	if !refused.EligibleAt.Equal(frz.EndsAt) || len(refused.Freezes) != 1 || refused.Freezes[0].FreezeID != frz.ID || refused.Freezes[0].Reason != "incident 77" {
		t.Errorf("refusal = %+v; want eligible at the freeze's end, naming it", refused)
	}
	msg := err.Error()
	for _, want := range []string{"eligible at " + formatFreezeTime(frz.EndsAt.Local()), "frozen by ad-hoc freeze " + frz.ID + ` ("incident 77")`, "--override-freeze"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message lacks %q:\n%s", want, msg)
		}
	}
	doc, _ := json.Marshal(refused.toJSON())
	for _, want := range []string{`"reason":"deploy_frozen"`, `"eligible_at":"` + frz.EndsAt.Format(time.RFC3339Nano), `"freeze_id":"` + frz.ID} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("--json %s lacks %s", doc, want)
		}
	}
	if _, sent := fake.last(procPromote)["freezeOverrideReason"]; sent {
		t.Error("a promote without --override-freeze sent freezeOverrideReason")
	}

	// The override's local check: a CI job never overrides, and nothing is sent.
	ledger := envLedger{Bindings: s, Hosted: true}
	ci := func(k string) string {
		if k == "CI" {
			return "true"
		}
		return ""
	}
	before := fake.count(procPromote)
	if _, err := checkPromotionPolicy(ctx, io.Discard, t.TempDir(), ledger, promotionCheckInput{Env: "prod", Version: "v1", OverrideFreeze: "sev1", getenv: ci}); exitCodeForError(err) != exitNeedsHuman {
		t.Errorf("--override-freeze in CI = %v (exit %d); want exit 9", err, exitCodeForError(err))
	}
	if _, err := checkPromotionPolicy(ctx, io.Discard, t.TempDir(), ledger, promotionCheckInput{Env: "prod", Version: "v1", OverrideFreeze: "sev1", getenv: noEnv}); err != nil {
		t.Errorf("a person's --override-freeze on a control plane that judges freezes = %v", err)
	}
	if fake.count(procPromote) != before {
		t.Error("the policy check sent a promote")
	}
	p, err := s.Append(ctx, release.Promotion{Env: "prod", Release: "v1", Kind: release.KindPromote}, appendGuard{FreezeOverrideReason: "sev1: hotfix"})
	if err != nil || p.Release != "v1" {
		t.Fatalf("overridden promote = %+v, %v", p, err)
	}
	if got := fake.last(procPromote)["freezeOverrideReason"]; got != "sev1: hotfix" {
		t.Errorf("freezeOverrideReason = %v", got)
	}
}

// A soak still running on a control plane that advertises
// enforces-promotion-soak: promotion_soak_pending, exit 4, eligible_at read
// from the refusal.
func TestHostedPromotionSoakPendingRefusal(t *testing.T) {
	ctx := context.Background()
	fake := newFakeFreezeControlPlane(map[string]string{"prod": "env-prod-id"}, release.CapabilityEnforcesPromotionSoak)
	eligible := time.Now().Add(50 * time.Minute).UTC().Truncate(time.Second)
	fake.soakEligibleAt = eligible
	s := newFreezeTestStore(t, fake)
	if _, err := s.Cut(ctx, ociRelease("v1", map[string]string{"api": sha("1")})); err != nil {
		t.Fatal(err)
	}
	_, err := s.Append(ctx, release.Promotion{Env: "prod", Release: "v1", Kind: release.KindPromote}, appendGuard{})
	var refused *promoteRefusedError
	if !errors.As(err, &refused) || refused.Reason != reasonPromotionSoakPending || exitCodeForError(err) != exitRefused {
		t.Fatalf("promote = %v (exit %d); want promotion_soak_pending, exit 4", err, exitCodeForError(err))
	}
	if !refused.EligibleAt.Equal(eligible) || len(refused.Freezes) != 0 {
		t.Errorf("refusal = %+v; want eligible at %v, no freezes", refused, eligible)
	}
	if !strings.Contains(err.Error(), "eligible at "+formatFreezeTime(eligible.Local())) || strings.Contains(err.Error(), "frozen by") {
		t.Errorf("message:\n%s", err.Error())
	}
	if doc, _ := json.Marshal(refused.toJSON()); !strings.Contains(string(doc), `"eligible_at":"`+eligible.Format(time.RFC3339)) {
		t.Errorf("--json %s lacks eligible_at", doc)
	}
}
