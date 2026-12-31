//go:build e2e

package cli

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/mlremediator"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// TestE2ENightlyMLRemediationExecutorRunTriggers runs the executor's image in mode
// act on a k3d cluster with fake GPUs and a one-pod CPU JobSet, against a
// stub control plane on the host that serves the run signals (slice 6), and
// proves, in order:
//
//  1. a hang: the stub serves a run-stalled finding for the JobSet; the
//     executor records a dump request (an Event on the run's pod, no exec),
//     deletes the pods of the current attempt, the JobSet restarts with
//     restart-attempt+1, and applied reports for dump, restart_workers and
//     resume reach the stub;
//
//  2. a straggler: the stub serves a straggler-rank finding naming the new
//     pod and its node; the executor cordons that node (replace cordons
//     first), deletes the rank's pod, and the run restarts off the node.
//
//     FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 50m -run TestE2ENightlyMLRemediationExecutorRunTriggers ./internal/cli/
func TestE2ENightlyMLRemediationExecutorRunTriggers(t *testing.T) {
	c := newMLRCluster(t, "fmlr", 2)
	cp := startMLRStubCP(t)
	t.Cleanup(func() {
		if t.Failed() {
			out, _ := exec.Command("kubectl", "--context", c.kctx, "-n", "forge-ml-remediation", "logs", "deployment/forge-ml-remediator", "--tail", "80").CombinedOutput()
			t.Logf("executor logs:\n%s", out)
		}
	})
	policy := c.applyExecutor(t, cp.URL, `mode = "act"
        namespaces = ["research"]
        rules = [forge.RemediationRule {on = "hang", do = ["dump", "restart_workers", "resume"]}
                 forge.RemediationRule {on = "straggler", do = ["replace", "resume"]}]
        max_actions_per_hour = 6
        max_cordoned = "2"`)
	if policy.Mode != "act" || len(policy.Rules) != 2 || policy.Rules[0].On != mlremediate.TriggerHang {
		t.Fatalf("rendered policy = %+v", policy)
	}
	mlWaitFor(c.ctx, t, 3*time.Minute, "the executor's first pull", func() (string, bool) {
		ex, pulls, _ := cp.snapshot()
		return fmt.Sprintf("exchanges %d pulls %d", ex, pulls), ex > 0 && pulls > 0
	})
	attemptOf := func() int {
		out := c.kubectl("-n", "research", "get", "pods", "-l", "jobset.sigs.k8s.io/jobset-name=train", "--field-selector", "status.phase=Running",
			"-o", `jsonpath={.items[*].metadata.labels.jobset\.sigs\.k8s\.io/restart-attempt}`)
		max := -1
		for _, f := range strings.Fields(out) {
			if v, err := strconv.Atoi(f); err == nil && v > max {
				max = v
			}
		}
		return max
	}
	trainPod := func() string {
		return strings.TrimSpace(c.kubectl("-n", "research", "get", "pods", "-l", "jobset.sigs.k8s.io/jobset-name=train",
			"--field-selector", "status.phase=Running", "-o", "jsonpath={.items[0].metadata.name}"))
	}
	applied := func(on, do string) (mlremediator.Report, bool) {
		_, _, rs := cp.snapshot()
		for _, r := range rs {
			if r.Transition == mlremediator.TransitionApplied && r.Action.On == on && r.Action.Do == do {
				return r, true
			}
		}
		return mlremediator.Report{}, false
	}

	// ── 1. a hang: dump, restart_workers, resume ──
	attempt0 := attemptOf()
	hungPod := trainPod()
	now := time.Now().UTC()
	cp.setWork(mlremediator.Work{Cursor: "hang", Signals: []mlremediator.Signal{{FindingID: "e2e-stall-1", RuleID: mlremediate.RuleRunStalled,
		RunUID: c.jobsetUID, ObservedAt: now, Since: now}}})
	for _, do := range []string{mlremediate.DoDump, mlremediate.DoRestartWorkers, mlremediate.DoResume} {
		mlWaitFor(c.ctx, t, 6*time.Minute, "applied hang "+do, func() (string, bool) {
			_, ok := applied(mlremediate.TriggerHang, do)
			_, _, rs := cp.snapshot()
			return fmt.Sprintf("%d reports", len(rs)), ok
		})
	}
	dump, _ := applied(mlremediate.TriggerHang, mlremediate.DoDump)
	restart, _ := applied(mlremediate.TriggerHang, mlremediate.DoRestartWorkers)
	if dump.Reason != mlremediator.ReasonDumpRequested {
		t.Errorf("dump reason = %q", dump.Reason)
	}
	if restart.Action.Run == nil || restart.Action.Run.UID != c.jobsetUID || restart.Action.Subject.Kind != "JobSet" {
		t.Errorf("restart_workers = %+v run %+v", restart.Action.Subject, restart.Action.Run)
	}
	if got := attemptOf(); got != attempt0+1 {
		t.Errorf("restart-attempt = %d, want %d", got, attempt0+1)
	}
	evs := c.kubectl("-n", "research", "get", "events", "--field-selector", "involvedObject.kind=Pod,involvedObject.name="+hungPod+",reason=ForgeRemediation",
		"-o", `jsonpath={.items[*].metadata.annotations.forge\.dev/remediation-dump-request}`)
	if !strings.Contains(evs, dump.Action.ID) {
		t.Errorf("no dump request Event on %s (got %q)", hungPod, evs)
	}
	mlWaitFor(c.ctx, t, time.Minute, "the JobSet's completion annotation", func() (string, bool) {
		a := strings.TrimSpace(c.kubectl("-n", "research", "get", "jobset", "train", "-o", `jsonpath={.metadata.annotations.forge\.dev/remediation}`))
		return a, a == restart.Action.ID
	})

	// ── 2. a straggler: cordon its node, replace, resume ──
	slowPod, slowNode := trainPod(), c.trainNode()
	now = time.Now().UTC()
	cp.setWork(mlremediator.Work{Cursor: "straggler", Signals: []mlremediator.Signal{{FindingID: "e2e-straggler-1", RuleID: mlremediate.RuleStragglerRank,
		RunUID: c.jobsetUID, Rank: 0, Pod: slowPod, Node: slowNode, ObservedAt: now, Since: now}}})
	for _, do := range []string{mlremediate.DoReplace, mlremediate.DoResume} {
		mlWaitFor(c.ctx, t, 6*time.Minute, "applied straggler "+do, func() (string, bool) {
			_, ok := applied(mlremediate.TriggerStraggler, do)
			return "", ok
		})
	}
	replace, _ := applied(mlremediate.TriggerStraggler, mlremediate.DoReplace)
	if replace.Action.Subject.Name != slowNode {
		t.Errorf("replace subject = %s, want %s", replace.Action.Subject.Name, slowNode)
	}
	if u := strings.TrimSpace(c.kubectl("get", "node", slowNode, "-o", "jsonpath={.spec.unschedulable}")); u != "true" {
		t.Errorf("the straggler's node %s was not cordoned", slowNode)
	}
	mlWaitFor(c.ctx, t, 6*time.Minute, "the run restarted off "+slowNode, func() (string, bool) {
		n := c.trainNode()
		return n, n != "" && n != slowNode && attemptOf() == attempt0+2
	})
}
