//go:build e2e

package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/mlremediator"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// TestE2ENightlyMLRemediationRewind runs the executor's image in mode act on a k3d
// cluster with a one-pod busybox JobSet whose template loads the rewind's
// ConfigMap (envFrom, optional), against the stub control plane and its stub
// training-run ledger. The test is the stub writer of checkpoints: attempt 1
// publishes steps 100, 200 and 300 through the ledger API. It proves, in
// order:
//
//  1. a loss-spike signal at step 250 for the run: the rule rewinds with
//     skip_data and declares no approve, so it defaults to approve = True:
//     the executor proposes and waits, changing nothing;
//
//  2. approved: the executor records the rewind on the ledger first (to the
//     fenced checkpoint at step 200, the newest before the spike, never 300),
//     writes the ConfigMap forge-rewind-train and deletes the run's pods; the
//     JobSet restarts with restart-attempt 1, and the new attempt's worker
//     starts with FORGE_RESUME_FROM = step 200's manifest, FORGE_RESUME_ATTEMPT
//     = 2 and FORGE_SKIP_DATA = 200:250; the rewind is reported applied;
//
//  3. the old attempt is fenced: its publish of step 400 is refused
//     attempt_fenced, and the new attempt's is accepted.
//
//     FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 40m -run TestE2ENightlyMLRemediationRewind ./internal/cli/
func TestE2ENightlyMLRemediationRewind(t *testing.T) {
	c := newMLRCluster(t, "fmlw", 1)
	cp := startMLRStubCP(t)
	host := strings.Replace(cp.URL, "host.k3d.internal", "127.0.0.1", 1)
	publish := func(attempt int, step int64) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"runId": c.jobsetUID, "phaseKey": "train", "attempt": attempt, "step": fmt.Sprint(step),
			"uri": fmt.Sprintf("file:///ckpt/train/attempt-%d/step-%d/manifest.json", attempt, step)})
		resp, err := http.Post(host+"/controlplane.v1.MlTrainingLedgerService/PublishMlCheckpoint", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		return resp.StatusCode, resp.Header.Get("X-Forge-Error-Reason")
	}
	for _, step := range []int64{100, 200, 300} {
		if code, why := publish(1, step); code != http.StatusOK {
			t.Fatalf("publish step %d: %d %s", step, code, why)
		}
	}

	policy := c.applyExecutor(t, cp.URL, `mode = "act"
        namespaces = ["research"]
        rules = [forge.RemediationRule {on = "loss_spike", do = ["rewind"], skip_data = True}]
        max_actions_per_hour = 6`)
	if len(policy.Rules) != 1 || !policy.Rules[0].Approve || !policy.Rules[0].SkipData {
		t.Fatalf("rendered rule = %+v, want a rewind with skip_data that defaults to approve", policy.Rules)
	}
	spike := mlremediator.Signal{FindingID: "f-spike", RuleID: mlremediate.RuleLossSpike, RunUID: c.jobsetUID, RunName: "train",
		RunNamespace: "research", Step: 250, ObservedAt: time.Now()}
	cp.setWork(mlremediator.Work{Cursor: "spike", Signals: []mlremediator.Signal{spike}})
	report := func(transition string) (mlremediator.Report, bool) {
		_, _, rs := cp.snapshot()
		for _, r := range rs {
			if r.Transition == transition && r.Action.Do == mlremediate.DoRewind {
				return r, true
			}
		}
		return mlremediator.Report{}, false
	}

	// ── 1. proposed, awaiting a person ──
	var proposed mlremediator.Report
	mlWaitFor(c.ctx, t, 4*time.Minute, "a rewind awaiting approval", func() (string, bool) {
		r, ok := report(mlremediator.TransitionProposed)
		proposed = r
		return r.Reason, ok && r.Reason == mlremediator.ReasonAwaitApproval
	})
	if rw := proposed.Action.Rewind; rw == nil || rw.Checkpoint.Step != 200 || rw.SpikeStep != 250 || !rw.SkipData || rw.FromAttempt != 1 {
		t.Fatalf("proposed rewind = %+v", proposed.Action.Rewind)
	}
	cp.mu.Lock()
	rewound := len(cp.rewinds)
	cp.mu.Unlock()
	if rewound != 0 {
		t.Fatal("recorded a rewind before any approval")
	}

	// ── 2. approved: fence, ConfigMap, restart ──
	cp.setWork(mlremediator.Work{Cursor: "approved", Signals: []mlremediator.Signal{spike}, Approved: []mlremediator.Approval{{
		ActionID: proposed.Action.ID, ApprovedBy: "e2e@example.com", ApprovedAt: time.Now(),
		ExpiresAt: time.Now().Add(30 * time.Minute), PolicyDigest: policy.Digest()}}})
	mlWaitFor(c.ctx, t, 4*time.Minute, "the rewind applied", func() (string, bool) {
		_, ok := report(mlremediator.TransitionApplied)
		if f, failed := report(mlremediator.TransitionFailed); failed {
			t.Fatalf("rewind failed: %s", f.Reason)
		}
		return "", ok
	})
	cp.mu.Lock()
	recorded := append([]mlremediator.RewindRequest{}, cp.rewinds...)
	cp.mu.Unlock()
	if len(recorded) != 1 || recorded[0].CheckpointID != "2" || recorded[0].FromAttempt != 1 || recorded[0].SpikeStep != 250 || !recorded[0].SkipData || recorded[0].RunID != c.jobsetUID {
		t.Fatalf("ledger rewinds = %+v", recorded)
	}
	data := c.kubectl("-n", "research", "get", "configmap", "forge-rewind-train", "-o", "jsonpath={.data}")
	for _, want := range []string{`"FORGE_RESUME_FROM":"/ckpt/train/attempt-1/step-200/manifest.json"`, `"FORGE_RESUME_ATTEMPT":"2"`, `"FORGE_SKIP_DATA":"200:250"`} {
		if !strings.Contains(data, want) {
			t.Errorf("ConfigMap data %s lacks %s", data, want)
		}
	}
	var pod string
	mlWaitFor(c.ctx, t, 5*time.Minute, "the JobSet restarted as attempt 1", func() (string, bool) {
		names := strings.Fields(c.kubectl("-n", "research", "get", "pods", "-l", "jobset.sigs.k8s.io/jobset-name=train,jobset.sigs.k8s.io/restart-attempt=1",
			"--field-selector", "status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}"))
		if len(names) == 0 {
			return "no running pod of attempt 1", false
		}
		pod = names[0]
		return pod, true
	})
	var logs string
	mlWaitFor(c.ctx, t, time.Minute, "the new worker's resume env", func() (string, bool) {
		logs = c.kubectl("-n", "research", "logs", pod)
		return logs, strings.Contains(logs, "FORGE_RESUME_FROM=")
	})
	if !strings.Contains(logs, "FORGE_RESUME_FROM=/ckpt/train/attempt-1/step-200/manifest.json FORGE_RESUME_ATTEMPT=2 FORGE_SKIP_DATA=200:250") {
		t.Errorf("the restarted worker's env = %q, want it resuming from the fenced checkpoint at step 200", logs)
	}

	// ── 3. the old attempt is fenced ──
	if code, why := publish(1, 400); code == http.StatusOK || why != "attempt_fenced" {
		t.Errorf("a stale publish of attempt 1 = %d %q, want refused attempt_fenced", code, why)
	}
	if code, why := publish(2, 300); code != http.StatusOK {
		t.Errorf("the rewound attempt's publish = %d %q, want accepted", code, why)
	}
}
