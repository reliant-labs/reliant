package deploytarget

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cluster"
)

const (
	ownerStop    = `"DEPLOY_SUSPEND_REASON_OWNER"`
	stoppedWhy   = "stopped by the owner, so it does not run this release"
	howToStartIt = "suspended by its owner; resume it"
)

// rolloutRow is one pinned row in the control plane's wire form. stopped is the
// raw JSON of stoppedReason; "" leaves the field out, as an older control
// plane does.
func rolloutRow(name, phase, stopped, reason string) string {
	row := fmt.Sprintf(`{"name":%q,"phase":"DEPLOY_ROLLOUT_PHASE_%s","reason":%q,"lastError":%q`, name, phase, reason, howToStartIt)
	if stopped != "" {
		row += `,"observedState":"DEPLOY_OBSERVED_STATE_SUSPENDED","stoppedReason":` + stopped
	}
	return row + "}"
}

const readyOrders = `[{"name":"orders","observedState":"DEPLOY_OBSERVED_STATE_READY","verdict":"DEPLOY_VERDICT_CONVERGED"}]`

// stoppedWait runs the deploy's wait for the plan api, orders, against one
// scripted rollout that never changes.
func stoppedWait(t *testing.T, workloads []string, unpinned string, mode cluster.RolloutMode) (map[string]recordedObservation, time.Duration, error) {
	t.Helper()
	cp := &rolloutCP{phases: []string{"DEPLOY_ROLLOUT_PHASE_UNKNOWN"}, workloads: "[" + strings.Join(workloads, ",") + "]", unpinned: unpinned}
	seen := map[string]recordedObservation{}
	p := observingProvider(seen)
	p.Client, p.PollInterval = cp, time.Millisecond
	p.Rollout = cluster.RolloutPolicy{Mode: mode, Timeout: stoppedWaitBudget}
	start := time.Now()
	var err error
	captureStdout(t, func() { err = p.Deploy(context.Background(), promotedGroup("promo-1")) })
	return seen, time.Since(start), err
}

const stoppedWaitBudget = 300 * time.Millisecond

func TestHostedWait_EndsWhenOnlyStoppedAppsAreLeft(t *testing.T) {
	apiStopped := func(raw string) []string {
		return []string{rolloutRow("api", "UNKNOWN", raw, "api: "+stoppedWhy)}
	}
	for _, tc := range []struct {
		name      string
		workloads []string
		unpinned  string
		running   int
		says      []string
	}{
		{"beside a ready one", apiStopped(ownerStop), readyOrders, 1, []string{"went out to orders", "api: " + stoppedWhy, howToStartIt}},
		{"for billing", apiStopped(`"DEPLOY_SUSPEND_REASON_BILLING_LAPSED"`), readyOrders, 1, []string{"api: " + stoppedWhy}},
		{"for a reason this forge does not know", apiStopped(`"DEPLOY_SUSPEND_REASON_FROM_THE_FUTURE"`), readyOrders, 1, []string{"api: " + stoppedWhy}},
		{"for an unnamed reason", apiStopped(`999`), readyOrders, 1, []string{"api: " + stoppedWhy}},
		{"with no text", []string{rolloutRow("api", "UNKNOWN", ownerStop, "")}, readyOrders, 1, []string{"api: the app is stopped"}},
		{"every app", append(apiStopped(ownerStop), rolloutRow("orders", "UNKNOWN", ownerStop, "")), "[]", 0, []string{"no app runs this release"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			seen, took, err := stoppedWait(t, tc.workloads, tc.unpinned, cluster.RolloutWait)
			var stopped *AppsStoppedError
			if !errors.As(err, &stopped) || stopped.PromotionID != "promo-1" || len(stopped.Running) != tc.running {
				t.Fatalf("err = %v, want an *AppsStoppedError for promo-1 with %d running", err, tc.running)
			}
			if took >= stoppedWaitBudget {
				t.Errorf("waited %s, the whole budget, for an app no waiting starts", took)
			}
			for _, want := range tc.says {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("message does not say %q:\n%v", want, err)
				}
			}
			if hinted := strings.Contains(err.Error(), howToStartIt); hinted != (stopped.Stopped[0].Code == StopReasonOwner) {
				t.Errorf("how to start it is printed: %v, want it for an owner's stop alone:\n%v", hinted, err)
			}
			if starts := strings.Contains(err.Error(), "forge env start prod --target api"); starts != (stopped.Stopped[0].Code == StopReasonOwner) {
				t.Errorf("the start command is printed: %v, want it for an owner's stop alone:\n%v", starts, err)
			}
			if o := seen["api"]; o.state != cluster.RolloutStateNotWaited || o.err == nil {
				t.Errorf("api observed %+v, want NOT WAITED with why", o)
			}
			if o := seen["orders"]; tc.running == 1 && o.state != cluster.RolloutStateReady {
				t.Errorf("orders observed %+v, want ready", o)
			}
		})
	}
}

// Anything else that is not done keeps today's result: the wait runs to its
// timeout and fails, a stopped app beside it or not.
func TestHostedWait_AStoppedAppHidesNothing(t *testing.T) {
	orders := func(phase string) []string {
		return []string{rolloutRow("api", "UNKNOWN", ownerStop, ""), rolloutRow("orders", phase, "", "")}
	}
	for _, tc := range []struct {
		name      string
		workloads []string
		unpinned  string
	}{
		{"beside a broken app", orders("DEGRADED"), "[]"},
		{"beside one rolling out", orders("PROGRESSING"), "[]"},
		{"without the new pin", []string{rolloutRow("api", "PENDING", "", "api: promotion not applied yet")}, readyOrders},
		{"asleep and not serving", []string{rolloutRow("api", "UNKNOWN", `"DEPLOY_SUSPEND_REASON_SLEEPING"`, "")}, readyOrders},
		{"unspecified", []string{rolloutRow("api", "UNKNOWN", `"DEPLOY_SUSPEND_REASON_UNSPECIFIED"`, "")}, readyOrders},
		{"an older control plane", []string{rolloutRow("api", "UNKNOWN", "", "")}, readyOrders},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, took, err := stoppedWait(t, tc.workloads, tc.unpinned, cluster.RolloutWait)
			var stopped *AppsStoppedError
			if err == nil || errors.As(err, &stopped) || !strings.Contains(err.Error(), "TIMED OUT") {
				t.Fatalf("err = %v, want the timeout", err)
			}
			if took < stoppedWaitBudget {
				t.Errorf("gave up after %s, before the budget of %s", took, stoppedWaitBudget)
			}
		})
	}
}

// --rollout warn is the caller's to apply: it must first learn that the
// release does not run everywhere.
func TestHostedWait_StoppedAppsAreReturnedUnderWarnToo(t *testing.T) {
	_, _, err := stoppedWait(t, []string{rolloutRow("api", "UNKNOWN", ownerStop, "")}, readyOrders, cluster.RolloutWarn)
	var stopped *AppsStoppedError
	if !errors.As(err, &stopped) {
		t.Fatalf("err = %v, want an *AppsStoppedError", err)
	}
}

func TestStopReason_Decodes(t *testing.T) {
	for raw, want := range map[string]bool{
		`"DEPLOY_SUSPEND_REASON_OWNER"`: true, `1`: true, `2`: true, `999`: true, `"SOMETHING_NEW"`: true,
		`"DEPLOY_SUSPEND_REASON_UNSPECIFIED"`: false, `0`: false, `null`: false, `""`: false,
		`"DEPLOY_SUSPEND_REASON_SLEEPING"`: false, `5`: false,
	} {
		var r StopReason
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			t.Errorf("%s: %v", raw, err)
		} else if r.Stopped() != want {
			t.Errorf("%s: Stopped() = %v, want %v", raw, r.Stopped(), want)
		}
	}
	var r StopReason
	if err := json.Unmarshal([]byte(`{}`), &r); err == nil {
		t.Error("an object decoded as a stop reason")
	}
}
