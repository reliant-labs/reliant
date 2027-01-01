package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cluster"
	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	testStopReason = "stopped by the owner, so it does not run this release"
	testStopHint   = "suspended by its owner; resume it"
)

func stoppedRow(code string) wireWorkloadRollout {
	return wireWorkloadRollout{Name: "worker", Phase: wireRolloutPhaseUnknown, ObservedState: "DEPLOY_OBSERVED_STATE_SUSPENDED",
		StoppedReason: deploytarget.StopReason(code), Reason: "worker: " + testStopReason, LastError: testStopHint}
}

func rowIn(name, phase string) wireWorkloadRollout {
	return wireWorkloadRollout{Name: name, Phase: phase}
}

const ownerStopped = "DEPLOY_SUSPEND_REASON_OWNER"

// The rollout phase beside each set of rows is the one the control plane gives
// it: a stopped app reads unknown, and hides no app that is still moving.
func TestEnvWait_StoppedApps(t *testing.T) {
	stable, serving := rowIn("api", wireRolloutPhaseSucceeded), rowIn("api", wireRolloutPhaseStabilizing)
	older := stoppedRow("")
	for _, tc := range []struct {
		name    string
		phase   string
		rows    []wireWorkloadRollout
		opts    func(*envWaitOptions)
		exit    int
		stopped bool
	}{
		{"beside a finished app", wireRolloutPhaseUnknown, []wireWorkloadRollout{stable, stoppedRow(ownerStopped)}, nil, exitUndetermined, true},
		{"for billing", wireRolloutPhaseUnknown, []wireWorkloadRollout{stable, stoppedRow("DEPLOY_SUSPEND_REASON_BILLING_LAPSED")}, nil, exitUndetermined, true},
		{"for an unknown reason", wireRolloutPhaseUnknown, []wireWorkloadRollout{stable, stoppedRow("999")}, nil, exitUndetermined, true},
		{"every app", wireRolloutPhaseUnknown, []wireWorkloadRollout{stoppedRow(ownerStopped)}, nil, exitUndetermined, true},
		{"a single read", wireRolloutPhaseUnknown, []wireWorkloadRollout{stable, stoppedRow(ownerStopped)}, func(o *envWaitOptions) { o.Once = true }, exitUndetermined, true},
		// The rollout's own phase is STABILIZING here, which --until-serving
		// takes for done: exit 0 with an app that does not run the release.
		{"until serving, beside a serving app", wireRolloutPhaseStabilizing, []wireWorkloadRollout{serving, stoppedRow(ownerStopped)}, func(o *envWaitOptions) { o.UntilServing = true }, exitUndetermined, true},

		{"beside an app in its stability window", wireRolloutPhaseStabilizing, []wireWorkloadRollout{serving, stoppedRow(ownerStopped)}, nil, exitTimedOut, false},
		{"beside one rolling out", wireRolloutPhaseProgressing, []wireWorkloadRollout{rowIn("api", wireRolloutPhaseProgressing), stoppedRow(ownerStopped)}, nil, exitTimedOut, false},
		{"beside a broken app", wireRolloutPhaseDegraded, []wireWorkloadRollout{rowIn("api", wireRolloutPhaseDegraded), stoppedRow(ownerStopped)}, nil, exitWrong, false},
		{"beside one that cannot be seen", wireRolloutPhaseUnknown, []wireWorkloadRollout{rowIn("api", wireRolloutPhaseUnknown), stoppedRow(ownerStopped)}, nil, exitUndetermined, false},
		{"without the new pin", wireRolloutPhasePending, []wireWorkloadRollout{stable, rowIn("worker", wireRolloutPhasePending)}, nil, exitTimedOut, false},
		{"asleep", wireRolloutPhaseSucceeded, []wireWorkloadRollout{stable, {Name: "worker", Phase: wireRolloutPhaseSucceeded, StoppedReason: "DEPLOY_SUSPEND_REASON_SLEEPING"}}, nil, exitOK, false},
		{"an older control plane", wireRolloutPhaseUnknown, []wireWorkloadRollout{stable, older}, nil, exitUndetermined, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeRollout(tc.phase)
			fake.workloads = tc.rows
			opts := waitOpts(fake)
			if tc.stopped {
				opts.Timeout = time.Minute // ends by itself, or the test says so
			}
			if tc.opts != nil {
				tc.opts(&opts)
			}
			start := time.Now()
			report, err := waitForRollout(context.Background(), "prod", opts)
			if got := exitCodeForError(err); got != tc.exit {
				t.Errorf("exit code = %d, want %d (%v)", got, tc.exit, err)
			}
			if got := stoppedOf(err) != nil; got != tc.stopped {
				t.Fatalf("ended on stopped apps: %v, want %v (%v)", got, tc.stopped, err)
			}
			if !tc.stopped {
				if tc.exit != exitOK && time.Since(start) < opts.Timeout {
					t.Errorf("gave up after %s, before the budget of %s", time.Since(start), opts.Timeout)
				}
				return
			}
			if time.Since(start) > 10*time.Second {
				t.Errorf("waited %s for an app no waiting starts", time.Since(start))
			}
			if report.Phase != wirePhaseAppsStopped || report.Stopped == nil || report.Stopped.Apps[0].Reason != testStopReason {
				t.Errorf("document: phase %q, stopped %+v", report.Phase, report.Stopped)
			}
			if !strings.Contains(err.Error(), "worker: "+testStopReason) {
				t.Errorf("message does not give the reason:\n%v", err)
			}
		})
	}
}

// --stable-for still holds the running apps after the last one finished.
func TestEnvWait_StoppedAppsKeepTheStableForHold(t *testing.T) {
	fake := newFakeRollout(wireRolloutPhaseUnknown)
	fake.workloads = []wireWorkloadRollout{rowIn("api", wireRolloutPhaseSucceeded), stoppedRow(ownerStopped)}
	opts := waitOpts(fake)
	opts.Timeout, opts.StableFor = time.Minute, 30*time.Millisecond
	start := time.Now()
	if _, err := waitForRollout(context.Background(), "prod", opts); stoppedOf(err) == nil {
		t.Fatalf("err = %v, want the stopped apps", err)
	}
	if took := time.Since(start); took < opts.StableFor {
		t.Errorf("held %s, want at least %s", took, opts.StableFor)
	}
}

func TestEnvWait_StoppedAppsInTheJSONDocument(t *testing.T) {
	fake := newFakeRollout(wireRolloutPhaseUnknown)
	fake.workloads = []wireWorkloadRollout{rowIn("api", wireRolloutPhaseSucceeded), stoppedRow(ownerStopped)}
	opts := waitOpts(fake)
	opts.JSON = true
	out := captureStdout(t, func() { _ = runEnvWait(context.Background(), "prod", opts) })
	var doc struct {
		OK       bool              `json:"ok"`
		ExitCode int               `json:"exit_code"`
		Phase    string            `json:"phase"`
		Stopped  deployStoppedJSON `json:"stopped"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
	if doc.OK || doc.ExitCode != exitUndetermined || doc.Phase != "apps_stopped" || len(doc.Stopped.Apps) != 1 || len(doc.Stopped.Running) != 1 {
		t.Fatalf("document = %+v", doc)
	}
	if app := doc.Stopped.Apps[0]; app.Name != "worker" || app.StoppedReason != "owner" || app.Hint != testStopHint || app.Start != "forge env start prod --target worker" {
		t.Errorf("stopped app = %+v", app)
	}
}

func stoppedPublish() *deploytarget.AppsStoppedError {
	return &deploytarget.AppsStoppedError{Env: "prod", PromotionID: "promo-1", Running: []string{"api"},
		Stopped: []deploytarget.StoppedApp{deploytarget.NewStoppedApp("worker", ownerStopped, "worker: "+testStopReason, testStopHint)}}
}

func TestRenderPromotePlan_StoppedAppsAreNotAFailure(t *testing.T) {
	log := &shipLog{}
	err := asStopped(log.run([]string{"[hosted] published"}, func() error { return fmt.Errorf("deploy hosted: %w", stoppedPublish()) }))
	if got := exitCodeForError(err); got != exitUndetermined {
		t.Fatalf("exit code = %d, want %d", got, exitUndetermined)
	}
	plan := promotePlan{Env: "prod", Applied: true, Target: promotePlanTarget{Release: "v2"}}
	plan.recordFollow(log, err)
	var out bytes.Buffer
	renderPromotePlanText(&out, plan)
	got := out.String() + plan.Note
	for _, want := range []string{"DEPLOYED, WITH STOPPED APPS", "Nothing has failed", "shipped   [hosted] published", "worker: " + testStopReason, testStopHint, "start it with: forge env start prod --target worker"} {
		if !strings.Contains(got, want) {
			t.Errorf("the plan does not say %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"FAILED", "failed after", "PARTLY", "--plan-only"} {
		if strings.Contains(got, bad) {
			t.Errorf("a deploy with a stopped app rendered %q:\n%s", bad, got)
		}
	}
}

// The publish's own wait ends on a stopped app while the others may still be in
// their stability window, so the health gate must run after it: an app that
// crashes there is exit 1.
func TestDeployRelease_StoppedAppsStillRunTheHealthGate(t *testing.T) {
	stopped := fmt.Errorf("deploy hosted: %w", stoppedPublish())
	mixed := func(store *hostedStore) envLedger {
		return envLedger{Bindings: store, Releases: store, Hosted: true, Mixed: true, HostedTiers: []hostedTier{{Name: "api", Kind: hostedTierWorkload}}}
	}
	pure := func(store *hostedStore) envLedger {
		return envLedger{Bindings: store, Releases: store, Hosted: true, HostedTiers: []hostedTier{{Name: "api", Kind: hostedTierWorkload}}}
	}
	for _, tc := range []struct {
		name    string
		ledger  func(*hostedStore) envLedger
		publish error
		warned  bool // the stop reached only the ship log (--rollout warn)
		gate    error
		exit    int
	}{
		{"mixed, still stopped", mixed, asStopped(stopped), false, asStopped(stoppedPublish()), exitUndetermined},
		{"mixed, another app crashes", mixed, asStopped(stopped), false, &exitCodeError{code: exitWrong, msg: "degraded"}, exitWrong},
		{"mixed, --rollout warn", mixed, nil, true, asStopped(stoppedPublish()), exitUndetermined},
		{"hosted, still stopped", pure, asStopped(stopped), false, asStopped(stoppedPublish()), exitUndetermined},
		{"hosted, another app crashes", pure, asStopped(stopped), false, &exitCodeError{code: exitWrong, msg: "degraded"}, exitWrong},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wait := capturedWait{err: tc.gate}
			wait.install(t)
			apply := capturedClientDeploy{err: tc.publish}
			apply.install(t)
			if tc.warned {
				runPromoteClientDeploy = func(_ context.Context, _ string, o deployOptions) error {
					if o.preflightOnly {
						return nil
					}
					return hostedStage(o.shipLog(), []string{"[hosted] published"}, cluster.RolloutWarn, func() error { return stopped })
				}
			}
			fake, store := hostedPromoteFixture(t, "v1")
			gstore := newGateTestStore(t, fake)
			useGateBackend(t, gateBackend{hosted: true, store: gstore, bindings: store})
			_, err := runHostedPromote(t, store, "v2", promoteOptions{Ledger: tc.ledger(store), Follow: waitByDefault()})
			if got := exitCodeForError(err); got != tc.exit {
				t.Errorf("exit code = %d, want %d (%v)", got, tc.exit, err)
			}
			if len(wait.calls) != 1 {
				t.Errorf("the health gate ran %d time(s), want 1", len(wait.calls))
			}
			cur, _, _ := store.Current(context.Background(), "prod")
			gates, lerr := gstore.listGates(context.Background(), cur.ID)
			if lerr != nil {
				t.Fatal(lerr)
			}
			for _, g := range gates {
				if g.Name == applyGateName && (g.Status == release.GateStatusPassed || g.Status == release.GateStatusFailed) {
					t.Errorf("recorded an apply gate %+v; the release neither runs everywhere nor failed", g)
				}
			}
		})
	}
}

// A stopped app does not keep the stages after the hosted one from shipping,
// and a stage that then fails decides the deploy.
func TestRunDeployStages_StoppedAppsDoNotStopTheDeploy(t *testing.T) {
	boom := errors.New("boom")
	for _, tc := range []struct {
		name     string
		frontend error
		exit     int
	}{{"the rest ships", nil, exitUndetermined}, {"a later stage fails", boom, exitWrong}} {
		t.Run(tc.name, func(t *testing.T) {
			var ran []deployStage
			step := func(s deployStage, err error) func() error {
				return func() error { ran = append(ran, s); return err }
			}
			done := 0
			err := runDeployStages("prod", []deployStage{stageHosted, stageLocal, stageFrontends}, map[deployStage]func() error{
				stageHosted: step(stageHosted, asStopped(stoppedPublish())), stageLocal: step(stageLocal, nil), stageFrontends: step(stageFrontends, tc.frontend),
			}, nil, deployOptions{}, false, func() { done++ })
			if got := exitCodeForError(err); got != tc.exit || len(ran) != 3 || done != 1 {
				t.Errorf("exit %d (%v), ran %v, workloads done %d time(s); want exit %d after all three stages", got, err, ran, done, tc.exit)
			}
		})
	}
}

func TestHostedStage_WarnPrintsTheStopAndRemembersIt(t *testing.T) {
	log := &shipLog{}
	var err error
	out := captureStdout(t, func() {
		err = hostedStage(log, []string{"[hosted] published"}, cluster.RolloutWarn, func() error { return stoppedPublish() })
	})
	if err != nil || !strings.Contains(out, "Warning:") || !strings.Contains(out, "worker: "+testStopReason) {
		t.Errorf("err = %v, printed %q; want nil and the warning", err, out)
	}
	if stoppedOf(log.outcome(nil)) == nil || len(log.Shipped()) != 1 || len(log.Partial()) != 0 {
		t.Errorf("log: outcome %v, shipped %v, partial %v", log.outcome(nil), log.Shipped(), log.Partial())
	}
}
