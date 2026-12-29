package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/ledgerfile"
	"github.com/reliant-labs/forge/pkg/release"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

// controlsLedger is a machine ledger for the freeze and soak judgements.
func controlsLedger(t *testing.T) (machineBindingStore, *ledgerfile.Store) {
	t.Helper()
	store, err := ledgerfile.Open(t.TempDir(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	return machineBindingStore{store: store}, store
}

// promoted records env running version from promotedAt, its apply finishing
// applied later (succeeded unless failed); applied < 0 records no apply.
func promoted(t *testing.T, store *ledgerfile.Store, env, id, version string, promotedAt time.Time, applied time.Duration, failed bool) {
	t.Helper()
	if err := store.ImportPromotion(release.Promotion{ID: id, Env: env, Release: version, Kind: release.KindPromote, PromotedAt: promotedAt}); err != nil {
		t.Fatal(err)
	}
	if applied < 0 {
		return
	}
	a, err := store.BeginApply(release.Apply{ID: "apply-" + id, Env: env, BundleID: "b-" + id, PromotionID: id, CreatedAt: promotedAt, DeadlineAt: promotedAt.Add(time.Hour)}, true)
	if err != nil {
		t.Fatal(err)
	}
	status := release.ApplySucceeded
	if failed {
		status = release.ApplyFailed
	}
	if err := store.FinishApply(env, release.ApplyOutcome{ApplyID: a.ID, Status: status, FinishedAt: promotedAt.Add(applied)}); err != nil {
		t.Fatal(err)
	}
}

func TestDeliveryControls_ScopedNoOp(t *testing.T) {
	ev, store := controlsLedger(t)
	if err := store.ImportPromotion(release.Promotion{ID: "scoped", Env: "prod", Release: "v2", Kind: release.KindPromote, Targets: []string{"api"}, PromotedAt: at("2026-03-06T10:00:00Z")}); err != nil {
		t.Fatal(err)
	}
	pol := freezePolicy(func(f *release.ShapeFreeze) { f.AllowRollback = false; f.Override = release.FreezeOverrideNone })
	for _, targets := range [][]string{nil, {"worker"}, {"api", "worker"}, {"api"}} {
		_, err := judgeDeliveryControls(context.Background(), io.Discard, pol, ev, promotionCheckInput{Env: "prod", Version: "v2", Targets: targets}, at("2026-03-07T12:00:00Z"))
		wantNoOp := len(targets) == 1 && targets[0] == "api"
		if wantNoOp {
			if err != nil {
				t.Fatal(err)
			}
		} else {
			var refused *promoteRefusedError
			if !errors.As(err, &refused) || refused.Reason != reasonDeployFrozen {
				t.Fatalf("targets %v: %v", targets, err)
			}
		}
	}
}

func TestDeliveryControls_FreezeAtWrite(t *testing.T) {
	for _, adhoc := range []bool{false, true} {
		t.Run(fmt.Sprint("adhoc=", adhoc), func(t *testing.T) {
			ev, store := controlsLedger(t)
			ctx := context.Background()
			now := at("2026-03-06T19:59:00Z") // Friday, before the weekly window
			pol := freezePolicy(func(f *release.ShapeFreeze) { f.AllowRollback = false })
			if adhoc {
				pol.Freeze.Windows = nil
			}
			in := promotionCheckInput{Env: "prod", Version: "v2", getenv: noEnv}
			if _, err := judgeDeliveryControls(ctx, io.Discard, pol, ev, in, now); err != nil {
				t.Fatal(err)
			}
			check, err := promotionFreezeCheck(ctx, io.Discard, pol, ev, in, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			// Confirmation and pre-record work finish after the freeze starts.
			now = now.Add(2 * time.Minute)
			if adhoc {
				if _, err := ev.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), Reason: "incident"}); err != nil {
					t.Fatal(err)
				}
			}
			p := release.Promotion{Env: "prod", Release: "v2", Kind: release.KindPromote}
			_, err = ev.Append(ctx, p, appendGuard{FreezeCheck: check})
			var refused *promoteRefusedError
			if !errors.As(err, &refused) || refused.Reason != reasonDeployFrozen {
				t.Fatalf("write: %v", err)
			}
			if history, err := store.Promotions("prod"); err != nil || len(history) != 0 {
				t.Fatalf("history %v: %v", history, err)
			}
			// A person's override records the final, not preflight, verdict.
			in.OverrideFreeze = "hotfix"
			check, err = promotionFreezeCheck(ctx, io.Discard, pol, ev, in, func() time.Time { return now })
			if err != nil {
				t.Fatal(err)
			}
			written, err := ev.Append(ctx, p, appendGuard{FreezeCheck: check})
			if err != nil {
				t.Fatal(err)
			}
			if len(written.Gates) != 1 || written.Gates[0].Details["outcome"] != "overridden" {
				t.Fatalf("gates: %+v", written.Gates)
			}
		})
	}
}

func TestReleaseStints_ReplacementMustShip(t *testing.T) {
	ev, store := controlsLedger(t)
	t0 := at("2026-03-02T10:00:00Z")
	promoted(t, store, "staging", "p1", "v1", t0, 0, false)
	promoted(t, store, "staging", "p2", "v2", t0.Add(20*time.Minute), time.Minute, true)
	promoted(t, store, "staging", "p3", "v3", t0.Add(30*time.Minute), -1, false)
	// Unlike a legacy binding, an unfinished apply is not running.
	if _, err := store.BeginApply(release.Apply{ID: "pending", Env: "staging", BundleID: "b3", PromotionID: "p3", CreatedAt: t0.Add(30 * time.Minute), DeadlineAt: t0.Add(3 * time.Hour)}, true); err != nil {
		t.Fatal(err)
	}
	stints, err := ev.ReleaseStints("staging", "v1")
	if err != nil || len(stints) != 1 || !stints[0].End.IsZero() {
		t.Fatalf("stints %+v: %v", stints, err)
	}
	g := release.ShapeHealthGate{MinSoak: "1h"}
	if v := g.JudgeSoak("staging", stints, t0.Add(80*time.Minute)); v.Outcome != release.SoakMet {
		t.Fatalf("soak: %+v", v)
	}
	// Reapplying v1 after failed replacements keeps the original start.
	promoted(t, store, "staging", "p4", "v1", t0.Add(90*time.Minute), time.Minute, false)
	promoted(t, store, "staging", "p5", "v4", t0.Add(100*time.Minute), 5*time.Minute, false)
	stints, err = ev.ReleaseStints("staging", "v1")
	if err != nil || len(stints) != 1 || !stints[0].Start.Equal(t0) || !stints[0].End.Equal(t0.Add(105*time.Minute)) {
		t.Fatalf("stints %+v: %v", stints, err)
	}
}

func noEnv(string) string { return "" }

var weekendFreeze = release.ShapeFreeze{Mode: release.DeliveryEnforce, AllowRollback: true, Override: release.FreezeOverrideReason, Windows: []release.ShapeFreezeWindow{
	{Name: "weekend", Reason: "no weekend deploys", Timezone: "America/New_York", WeeklyStart: "Fri 15:00", WeeklyEnd: "Mon 09:00"},
}}

func freezePolicy(edit func(*release.ShapeFreeze)) *release.ShapeDeliveryPolicy {
	p := release.DefaultSelfHostedDeliveryPolicy()
	f := weekendFreeze
	if edit != nil {
		edit(&f)
	}
	p.Freeze = &f
	return &p
}

// The freeze, judged on the shared clock at instants either side of a
// weekly window's end across both of America/New_York's DST changes, with
// the no-op, the rollback, audit, the override rules and ad-hoc freezes.
func TestDeliveryControls_Freeze(t *testing.T) {
	ctx := context.Background()
	ev, store := controlsLedger(t)
	// prod ran v1, then runs v2; v0 was judged FAIL there.
	promoted(t, store, "prod", "p0", "v0", at("2026-02-01T10:00:00Z"), time.Minute, false)
	if err := store.AppendGates("prod", "p0", []release.Gate{{Name: releaseHealthGateName, Status: release.GateStatusFailed}}); err != nil {
		t.Fatal(err)
	}
	promoted(t, store, "prod", "p1", "v1", at("2026-02-02T10:00:00Z"), time.Minute, false)
	promoted(t, store, "prod", "p2", "v2", at("2026-02-03T10:00:00Z"), time.Minute, false)
	incident, err := ev.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: at("2026-03-10T12:00:00Z"), EndsAt: at("2026-03-10T15:00:00Z"), Reason: "incident 4411"})
	if err != nil {
		t.Fatal(err)
	}
	lifted, err := ev.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: at("2026-03-11T12:00:00Z"), EndsAt: at("2026-03-11T15:00:00Z"), Reason: "release night"})
	if err != nil {
		t.Fatal(err)
	}
	// Lifted after the fact (the verb lifts only what still stands now).
	if _, err := store.ChangeFreezes("prod", func([]release.DeployFreeze) (ledgerfile.FreezeChange, error) {
		return ledgerfile.FreezeChange{Lifts: []ledgerfile.FreezeLift{{FreezeID: lifted.ID, DeployFreezeLift: release.DeployFreezeLift{Reason: "shipped early", At: at("2026-03-11T12:30:00Z")}}}}, nil
	}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		pol      *release.ShapeDeliveryPolicy
		version  string
		override string
		at       string
		// wantRefusal is the refusal reason, "" for admitted; wantOutcome
		// the gate's outcome ("" for no gate).
		wantRefusal, wantOutcome string
		wantEligible             string
	}{
		{"a weekday", freezePolicy(nil), "v3", "", "2026-03-04T17:00:00Z", "", "", ""},
		{"spring: 08:59 EDT", freezePolicy(nil), "v3", "", "2026-03-09T12:59:00Z", release.RefusalDeployFrozen, "", "2026-03-09T13:00:00Z"},
		{"spring: 09:30 EDT is clear", freezePolicy(nil), "v3", "", "2026-03-09T13:30:00Z", "", "", ""},
		{"fall: 08:30 EST is frozen", freezePolicy(nil), "v3", "", "2026-11-02T13:30:00Z", release.RefusalDeployFrozen, "", "2026-11-02T14:00:00Z"},
		{"fall: 09:00 EST is clear", freezePolicy(nil), "v3", "", "2026-11-02T14:00:00Z", "", "", ""},
		{"a redeploy of what runs is a no-op", freezePolicy(nil), "v2", "", "2026-03-07T12:00:00Z", "", "", ""},
		{"a rollback is admitted", freezePolicy(nil), "v1", "", "2026-03-07T12:00:00Z", "", "rollback", ""},
		{"a release judged FAIL here is no rollback", freezePolicy(nil), "v0", "", "2026-03-07T12:00:00Z", release.RefusalDeployFrozen, "", "2026-03-09T13:00:00Z"},
		{"allow_rollback off", freezePolicy(func(f *release.ShapeFreeze) { f.AllowRollback = false }), "v1", "", "2026-03-07T12:00:00Z", release.RefusalDeployFrozen, "", "2026-03-09T13:00:00Z"},
		{"audit admits and records", freezePolicy(func(f *release.ShapeFreeze) { f.Mode = release.DeliveryAudit }), "v3", "", "2026-03-07T12:00:00Z", "", "audit", ""},
		{"off judges nothing", freezePolicy(func(f *release.ShapeFreeze) { f.Mode = release.DeliveryOff }), "v3", "", "2026-03-07T12:00:00Z", "", "", ""},
		{"a person's override", freezePolicy(nil), "v3", "sev1 hotfix", "2026-03-07T12:00:00Z", "", "overridden", ""},
		{"override none", freezePolicy(func(f *release.ShapeFreeze) { f.Override = release.FreezeOverrideNone }), "v3", "sev1 hotfix", "2026-03-07T12:00:00Z", release.RefusalDeployFrozen, "", "2026-03-09T13:00:00Z"},
		{"an override with nothing frozen", freezePolicy(nil), "v3", "sev1 hotfix", "2026-03-04T17:00:00Z", "", "", ""},
		// Ad-hoc freezes, with no window declared (the defaults) and beside one.
		{"ad-hoc, nothing declared", nil, "v3", "", "2026-03-10T14:00:00Z", release.RefusalDeployFrozen, "", "2026-03-10T15:00:00Z"},
		{"ad-hoc ended", nil, "v3", "", "2026-03-10T15:00:00Z", "", "", ""},
		{"ad-hoc lifted", nil, "v3", "", "2026-03-11T13:00:00Z", "", "", ""},
		{"ad-hoc rollback", nil, "v1", "", "2026-03-10T14:00:00Z", "", "rollback", ""},
		{"ad-hoc under a declared audit freeze", freezePolicy(func(f *release.ShapeFreeze) { f.Mode = release.DeliveryAudit }), "v3", "", "2026-03-10T14:00:00Z", "", "audit", ""},
	} {
		in := promotionCheckInput{Env: "prod", Version: tc.version, OverrideFreeze: tc.override, Promoter: "ana", getenv: noEnv}
		gates, err := judgeDeliveryControls(ctx, io.Discard, tc.pol, ev, in, at(tc.at))
		if tc.wantRefusal != "" {
			var refused *promoteRefusedError
			if !errors.As(err, &refused) || refused.Reason != tc.wantRefusal || refused.ExitCode() != exitRefused {
				t.Errorf("%s: err = %v, want %s (exit 4)", tc.name, err, tc.wantRefusal)
				continue
			}
			if got := refused.EligibleAt.UTC().Format(time.RFC3339); got != tc.wantEligible || len(refused.Freezes) == 0 {
				t.Errorf("%s: eligible at %s (freezes %v), want %s", tc.name, got, refused.Freezes, tc.wantEligible)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if tc.wantOutcome == "" {
			if len(gates) != 0 {
				t.Errorf("%s: recorded %+v, want nothing", tc.name, gates)
			}
			continue
		}
		if len(gates) != 1 || gates[0].Name != release.DeployFreezeGateName || gates[0].Details["outcome"] != tc.wantOutcome {
			t.Errorf("%s: gates %+v, want one %s gate, outcome %s", tc.name, gates, release.DeployFreezeGateName, tc.wantOutcome)
			continue
		}
		if wantFailed := tc.wantOutcome == "audit"; (gates[0].Status == release.GateStatusFailed) != wantFailed {
			t.Errorf("%s: gate status %s", tc.name, gates[0].Status)
		}
		if tc.wantOutcome == "overridden" && (gates[0].Details["override_reason"] != tc.override || gates[0].Details["overridden_by"] != "ana") {
			t.Errorf("%s: override not recorded: %+v", tc.name, gates[0].Details)
		}
	}
	_ = incident
}

// --override-freeze is a person's act: CI, --actor or a machine token refuse
// it (exit 9) before anything is judged, frozen or not.
func TestDeliveryControls_OverrideIsAPersonsAct(t *testing.T) {
	ctx := context.Background()
	ev, _ := controlsLedger(t)
	env := func(kv ...string) func(string) string {
		return func(k string) string {
			for i := 0; i+1 < len(kv); i += 2 {
				if kv[i] == k {
					return kv[i+1]
				}
			}
			return ""
		}
	}
	for name, tc := range map[string]struct {
		actor  string
		getenv func(string) string
		want   string
	}{
		"a person":        {"", noEnv, ""},
		"CI":              {"", env("CI", "true"), "CI job"},
		"GitHub Actions":  {"", env("GITHUB_ACTIONS", "true"), "CI job"},
		"--actor":         {"rc-train", noEnv, "names an automation"},
		"a machine token": {"", env(cloud.DefaultTokenEnv, "fcp_x"), "machine token"},
		"a GitHub run id": {"", env("GITHUB_REPOSITORY", "acme/app", "GITHUB_RUN_ID", "42", "GITHUB_RUN_ATTEMPT", "1"), "CI job"},
		"no override, CI": {"", env("CI", "true"), "-"},
	} {
		in := promotionCheckInput{Env: "prod", Version: "v3", OverrideFreeze: "sev1", Actor: tc.actor, getenv: tc.getenv}
		if tc.want == "-" {
			in.OverrideFreeze = ""
		}
		// A weekday: the check is made before anything is judged.
		_, err := judgeDeliveryControls(ctx, io.Discard, freezePolicy(nil), ev, in, at("2026-03-04T17:00:00Z"))
		switch {
		case tc.want == "" || tc.want == "-":
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
		default:
			var ec exitCodeError
			if !errors.As(err, &ec) || ec.code != exitNeedsHuman || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want exit 9 naming %q", name, err, tc.want)
			}
		}
	}
}

// The health gate's soak and "ran there", judged from where the release ran
// on the machine ledger.
func TestDeliveryControls_Soak(t *testing.T) {
	ctx := context.Background()
	ev, store := controlsLedger(t)
	t0 := at("2026-03-02T10:00:00Z")
	// staging: v1 judged FAIL; v2 applied 5m after its promotion and still
	// running; v0's only apply failed; v4 ran 20m then was replaced by v2.
	promoted(t, store, "staging", "s0", "v0", t0.Add(-4*time.Hour), time.Minute, true)
	promoted(t, store, "staging", "s1", "v1", t0.Add(-3*time.Hour), time.Minute, false)
	if err := store.AppendGates("staging", "s1", []release.Gate{{Name: releaseHealthGateName, Status: release.GateStatusFailed, Summary: "release health FAIL"}}); err != nil {
		t.Fatal(err)
	}
	promoted(t, store, "staging", "s4", "v4", t0.Add(-20*time.Minute), -1, false)
	promoted(t, store, "staging", "s2", "v2", t0, 5*time.Minute, false)

	soak := func(edit func(*release.ShapeHealthGate)) *release.ShapeDeliveryPolicy {
		p := release.DefaultSelfHostedDeliveryPolicy()
		g := release.ShapeHealthGate{Mode: release.DeliveryEnforce, After: []string{"staging"}, MinSoak: "1h"}
		if edit != nil {
			edit(&g)
		}
		p.HealthGate = &g
		return &p
	}
	for _, tc := range []struct {
		name, version, override string
		pol                     *release.ShapeDeliveryPolicy
		now                     time.Time
		wantRefusal             string
		wantExit                int
		wantEligible            time.Time
		wantOutcome             string
	}{
		{"soaking", "v2", "", soak(nil), t0.Add(30 * time.Minute), release.RefusalPromotionSoakPending, exitRefused, t0.Add(65 * time.Minute), ""},
		{"soaked", "v2", "", soak(nil), t0.Add(2 * time.Hour), "", 0, time.Time{}, "passed"},
		{"never ran there", "v9", "", soak(nil), t0, reasonHealthGateUnproven, exitRefused, time.Time{}, ""},
		{"its apply failed there", "v0", "", soak(nil), t0, reasonHealthGateUnproven, exitRefused, time.Time{}, ""},
		{"replaced before it soaked", "v4", "", soak(nil), t0.Add(2 * time.Hour), reasonHealthGateUnproven, exitRefused, time.Time{}, ""},
		{"judged FAIL there", "v1", "", soak(nil), t0, reasonHealthGateRegressed, exitWrong, time.Time{}, ""},
		{"require ran, no soak", "v2", "", soak(func(g *release.ShapeHealthGate) { g.MinSoak, g.Require = "", release.HealthGateRequireRan }), t0.Add(6 * time.Minute), "", 0, time.Time{}, "passed"},
		{"require ran: never shipped there", "v0", "", soak(func(g *release.ShapeHealthGate) { g.MinSoak, g.Require = "", release.HealthGateRequireRan }), t0, reasonHealthGateUnproven, exitRefused, time.Time{}, ""},
		{"overridden", "v2", "incident", soak(nil), t0.Add(30 * time.Minute), "", 0, time.Time{}, "overridden"},
		{"audit", "v9", "", soak(func(g *release.ShapeHealthGate) { g.Mode = release.DeliveryAudit }), t0, "", 0, time.Time{}, "audit"},
		// Nothing on a machine ledger shows real requests, however long the
		// release ran there.
		{"require traffic", "v2", "", soak(func(g *release.ShapeHealthGate) { g.MinSoak, g.Require = "", release.HealthGateRequireTraffic }), t0.Add(2 * time.Hour), reasonHealthGateUnproven, exitRefused, time.Time{}, ""},
		{"require traffic, judged FAIL there", "v1", "", soak(func(g *release.ShapeHealthGate) { g.MinSoak, g.Require = "", release.HealthGateRequireTraffic }), t0, reasonHealthGateRegressed, exitWrong, time.Time{}, ""},
		{"require traffic, audit", "v2", "", soak(func(g *release.ShapeHealthGate) {
			g.MinSoak, g.Require, g.Mode = "", release.HealthGateRequireTraffic, release.DeliveryAudit
		}), t0.Add(2 * time.Hour), "", 0, time.Time{}, "audit"},
		{"a gate that asks no soak is not judged here", "v9", "", soak(func(g *release.ShapeHealthGate) { g.MinSoak = "" }), t0, "", 0, time.Time{}, ""},
	} {
		in := promotionCheckInput{Env: "prod", Version: tc.version, OverrideHealthGate: tc.override, getenv: noEnv}
		gates, err := judgeDeliveryControls(ctx, io.Discard, tc.pol, ev, in, tc.now)
		if tc.wantRefusal != "" {
			var refused *promoteRefusedError
			if !errors.As(err, &refused) || refused.Reason != tc.wantRefusal || refused.ExitCode() != tc.wantExit || !refused.EligibleAt.Equal(tc.wantEligible) {
				t.Errorf("%s: err = %v (%+v), want %s exit %d eligible %v", tc.name, err, refused, tc.wantRefusal, tc.wantExit, tc.wantEligible)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if tc.wantOutcome == "" {
			if len(gates) != 0 {
				t.Errorf("%s: recorded %+v", tc.name, gates)
			}
			continue
		}
		if len(gates) != 1 || gates[0].Name != release.PromotionSoakGateName || gates[0].Details["outcome"] != tc.wantOutcome {
			t.Errorf("%s: gates %+v, want one %s gate, outcome %s", tc.name, gates, release.PromotionSoakGateName, tc.wantOutcome)
		}
	}
}

// A caller cannot forge the ledger's own freeze or soak verdict.
func TestDeliveryControls_ReservedGateNames(t *testing.T) {
	for _, name := range []string{release.DeployFreezeGateName, release.PromotionSoakGateName} {
		in := promotionCheckInput{Env: "prod", Version: "v3", Gates: []release.Gate{{Name: name, Status: release.GateStatusPassed}}, getenv: noEnv}
		if _, err := judgeDeliveryControls(context.Background(), io.Discard, nil, nil, in, time.Now()); err == nil || !strings.Contains(err.Error(), "records its own verdict") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Set and lift on the machine ledger: lifted and ended freezes stop standing,
// an id that is not standing is refused, and --all with none standing too.
func TestMachineLedgerFreezes_SetAndLift(t *testing.T) {
	ctx := context.Background()
	ev, _ := controlsLedger(t)
	now := time.Now().UTC()
	a, err := ev.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), Reason: "incident", SetBy: release.Actor{User: "ana"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := ev.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now.Add(time.Hour), EndsAt: now.Add(2 * time.Hour), Reason: "release night"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ev.SetDeployFreeze(ctx, release.DeployFreeze{Env: "prod", StartsAt: now.Add(-3 * time.Hour), EndsAt: now.Add(-2 * time.Hour), Reason: "over"}); err != nil {
		t.Fatal(err)
	}
	standing, err := ev.DeployFreezes(ctx, "prod", false)
	if err != nil || len(standing) != 2 {
		t.Fatalf("standing = %+v, %v; want the two not over", standing, err)
	}
	if all, _ := ev.DeployFreezes(ctx, "prod", true); len(all) != 3 {
		t.Errorf("all = %d freezes, want 3", len(all))
	}

	var ec exitCodeError
	if _, err := ev.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{IDs: []string{"frz-nope"}, Reason: "x"}); !errors.As(err, &ec) || ec.code != exitWrong {
		t.Errorf("unknown id: %v", err)
	}
	lifted, err := ev.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{IDs: []string{a.ID, a.ID}, Reason: "resolved", By: release.Actor{User: "bo"}})
	if err != nil || len(lifted) != 1 || lifted[0].Lift == nil || lifted[0].Lift.Reason != "resolved" {
		t.Fatalf("lift = %+v, %v", lifted, err)
	}
	if _, err := ev.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{IDs: []string{a.ID}, Reason: "again"}); err == nil {
		t.Error("lifting a lifted freeze again was accepted")
	}
	lifted, err = ev.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{All: true, Reason: "all clear"})
	if err != nil || len(lifted) != 1 || lifted[0].ID != b.ID {
		t.Fatalf("lift --all = %+v, %v; want the one still standing", lifted, err)
	}
	if _, err := ev.LiftDeployFreezes(ctx, "prod", freezeLiftRequest{All: true, Reason: "x"}); !errors.As(err, &ec) || ec.code != exitWrong {
		t.Errorf("--all with nothing standing: %v", err)
	}
	if standing, _ := ev.DeployFreezes(ctx, "prod", false); len(standing) != 0 {
		t.Errorf("still standing: %+v", standing)
	}
}

// An env whose ledger is a control plane: the override and the freeze verbs
// name the capability the control plane must advertise.
func TestFreezesOnControlPlane(t *testing.T) {
	ev, _ := controlsLedger(t)
	ledger := envLedger{Bindings: ev, Hosted: true}
	_, err := checkPromotionPolicy(context.Background(), io.Discard, t.TempDir(), ledger, promotionCheckInput{Env: "prod", Version: "v3", OverrideFreeze: "sev1"})
	var ec exitCodeError
	if !errors.As(err, &ec) || ec.code != exitWrong || !strings.Contains(err.Error(), release.CapabilityEnforcesDeployFreeze) {
		t.Errorf("hosted --override-freeze: %v", err)
	}
}

// The refusal's --json carries when waiting fixes it and what holds.
func TestDeployFrozenRefusalJSON(t *testing.T) {
	clears := at("2026-03-09T13:00:00Z")
	r := &promoteRefusedError{Reason: reasonDeployFrozen, EligibleAt: clears, Freezes: []release.FreezePeriod{{Window: "weekend", Reason: "r", Start: at("2026-03-06T20:00:00Z"), End: clears}}}
	b, err := json.Marshal(r.toJSON())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"reason":"deploy_frozen"`, `"eligible_at":"2026-03-09T13:00:00Z"`, `"window":"weekend"`, `"end":"2026-03-09T13:00:00Z"`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("refusal JSON %s lacks %s", b, want)
		}
	}
	if exitCodeForRefusal(reasonDeployFrozen) != exitRefused || exitCodeForRefusal(reasonPromotionSoakPending) != exitRefused {
		t.Error("deploy_frozen and promotion_soak_pending are exit 4: waiting fixes them")
	}
	if !strings.Contains(r.Error(), "--override-freeze") {
		t.Errorf("the refusal names no override: %s", r.Error())
	}
}

func TestFreezeSpan(t *testing.T) {
	now := at("2026-03-06T12:00:00Z")
	for name, tc := range map[string]struct {
		from, until, tz string
		dur             time.Duration
		start, end      string
		bad             string
	}{
		"for":                {dur: 2 * time.Hour, start: "2026-03-06T12:00:00Z", end: "2026-03-06T14:00:00Z"},
		"until RFC 3339":     {until: "2026-03-09T09:00:00-04:00", start: "2026-03-06T12:00:00Z", end: "2026-03-09T13:00:00Z"},
		"until in a zone":    {until: "2026-03-09T09:00", tz: "America/New_York", start: "2026-03-06T12:00:00Z", end: "2026-03-09T13:00:00Z"},
		"a bare date":        {until: "2026-03-10", tz: "UTC", start: "2026-03-06T12:00:00Z", end: "2026-03-10T00:00:00Z"},
		"from and for":       {from: "2026-03-07T00:00:00Z", dur: time.Hour, start: "2026-03-07T00:00:00Z", end: "2026-03-07T01:00:00Z"},
		"no end":             {bad: "--until <time> or --for"},
		"until in the past":  {until: "2026-03-01T00:00:00Z", bad: "in the past"},
		"a bad time":         {until: "monday", bad: "not RFC 3339"},
		"a bad zone":         {until: "2026-03-09T09:00", tz: "Mars/Olympus", bad: "IANA"},
		"Local is no zone":   {until: "2026-03-09T09:00", tz: "Local", bad: "IANA"},
		"a negative for":     {dur: -time.Hour, bad: "positive"},
		"a bad from":         {from: "soon", dur: time.Hour, bad: "--from"},
		"until in a zone 2x": {until: "2026-11-02 09:00", tz: "America/New_York", start: "2026-03-06T12:00:00Z", end: "2026-11-02T14:00:00Z"},
	} {
		start, end, err := freezeSpan(now, tc.from, tc.until, tc.dur, tc.tz)
		if tc.bad != "" {
			if err == nil || !strings.Contains(err.Error(), tc.bad) {
				t.Errorf("%s: err = %v, want %q", name, err, tc.bad)
			}
			continue
		}
		if err != nil || start.UTC().Format(time.RFC3339) != tc.start || end.UTC().Format(time.RFC3339) != tc.end {
			t.Errorf("%s: %s – %s, %v; want %s – %s", name, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339), err, tc.start, tc.end)
		}
	}
}
