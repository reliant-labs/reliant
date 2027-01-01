//go:build e2e

package cli

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/mlremediator"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// TestE2ENightlyMLRemediationExecutorActChaos runs the executor's image in mode act
// on a k3d cluster of three fake-GPU nodes running a one-pod JobSet, against
// a stub control plane on the host, and proves, in order:
//
//  1. a GPU fault (GPUProblem=True) on the run's node: the node is cordoned
//     and annotated with the action id, the run's pod is deleted, the JobSet
//     restarts with restart-attempt+1 on another node, the JobSet carries
//     the completion annotation, and applied reports for cordon_node,
//     replace and resume reach the stub;
//
//  2. a storm past max_actions_per_hour (2, spent by step 1): a fault on the
//     run's new node is suppressed for the budget, the executor halts (its
//     Lease carries forge.dev/remediation-halted), the suppressed report
//     reaches the stub, and nothing more changes;
//
//  3. an approval round trip: re-rendered with approve = True and resumed by
//     removing the Lease annotation (the documented manual resume), the
//     executor proposes and waits; once the stub hands it approvals for this
//     policy digest it cordons and replaces, reports applied, and the run
//     restarts again.
//
// It runs nightly, like the other k3d ML e2es: on the loaded main-gate host
// its cluster could not start in time (forge main red at 466dac64a0ab). The
// product race it caught (markJobSet dropping a resume, control-plane#4985)
// stays gated by internal/mlremediator's TestAct_MarkRetriesAStaleResourceVersion.
//
//	FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 50m -run TestE2ENightlyMLRemediationExecutorActChaos ./internal/cli/
func TestE2ENightlyMLRemediationExecutorActChaos(t *testing.T) {
	c := newMLRCluster(t, "fmla", 2)
	cp := startMLRStubCP(t)
	policy := c.applyExecutor(t, cp.URL, `mode = "act"
        namespaces = ["research"]
        rules = [forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}]
        max_actions_per_hour = 2
        max_cordoned = "2"`)
	if policy.Mode != "act" {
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
	applied := func(node, do string) (mlremediator.Report, bool) {
		_, _, rs := cp.snapshot()
		for _, r := range rs {
			if r.Transition == mlremediator.TransitionApplied && r.Action.Subject.Name == node && r.Action.Do == do {
				return r, true
			}
		}
		return mlremediator.Report{}, false
	}

	// ── 1. a GPU fault: cordon, replace, resume ──
	first := c.trainNode()
	attempt0 := attemptOf()
	c.plantGPUProblem(t, first)
	for _, do := range []string{mlremediate.DoCordonNode, mlremediate.DoReplace, mlremediate.DoResume} {
		mlWaitFor(c.ctx, t, 6*time.Minute, "applied "+do+" on "+first, func() (string, bool) {
			_, ok := applied(first, do)
			_, _, rs := cp.snapshot()
			return fmt.Sprintf("%d reports", len(rs)), ok
		})
	}
	cordon, _ := applied(first, mlremediate.DoCordonNode)
	replace, _ := applied(first, mlremediate.DoReplace)
	resume, _ := applied(first, mlremediate.DoResume)
	if u := strings.TrimSpace(c.kubectl("get", "node", first, "-o", "jsonpath={.spec.unschedulable}")); u != "true" {
		t.Errorf("%s not cordoned", first)
	}
	if a := strings.TrimSpace(c.kubectl("get", "node", first, "-o", `jsonpath={.metadata.annotations.forge\.dev/remediation}`)); a != cordon.Action.ID {
		t.Errorf("%s annotation = %q, want %s", first, a, cordon.Action.ID)
	}
	second := c.trainNode()
	if second == "" || second == first {
		t.Fatalf("the run did not move off %s (now on %q)", first, second)
	}
	if got := attemptOf(); got != attempt0+1 {
		t.Errorf("restart-attempt = %d, want %d", got, attempt0+1)
	}
	if replace.Action.Run == nil || replace.Action.Run.UID != c.jobsetUID {
		t.Errorf("replace run = %+v, want the JobSet %s", replace.Action.Run, c.jobsetUID)
	}
	t.Logf("resume after %ds", resume.TimeToResumeSeconds)
	mlWaitFor(c.ctx, t, time.Minute, "the JobSet's completion annotation", func() (string, bool) {
		a := strings.TrimSpace(c.kubectl("-n", "research", "get", "jobset", "train", "-o", `jsonpath={.metadata.annotations.forge\.dev/remediation}`))
		return a, a == replace.Action.ID
	})

	// ── 2. a storm past the budget: suppressed, halted ──
	c.plantGPUProblem(t, second)
	mlWaitFor(c.ctx, t, 3*time.Minute, "a suppressed (budget) report for "+second, func() (string, bool) {
		_, _, rs := cp.snapshot()
		for _, r := range rs {
			if r.Transition == mlremediator.TransitionSuppressed && r.Action.Subject.Name == second && r.Reason == mlremediate.SuppressedBudget {
				return r.Action.Do, true
			}
		}
		return fmt.Sprintf("%d reports", len(rs)), false
	})
	mlWaitFor(c.ctx, t, time.Minute, "the halt on the Lease", func() (string, bool) {
		h := strings.TrimSpace(c.kubectl("-n", "forge-ml-remediation", "get", "lease", "forge-ml-remediator",
			"-o", `jsonpath={.metadata.annotations.forge\.dev/remediation-halted}`))
		return h, h != ""
	})
	if u := strings.TrimSpace(c.kubectl("get", "node", second, "-o", "jsonpath={.spec.unschedulable}")); u == "true" {
		t.Errorf("a halted executor cordoned %s", second)
	}
	if n := c.trainNode(); n != second {
		t.Errorf("a halted executor moved the run (now on %q)", n)
	}

	// ── 3. an approval round trip ──
	policy = c.applyExecutor(t, cp.URL, `mode = "act"
        namespaces = ["research"]
        rules = [forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"], approve = True}]
        max_actions_per_hour = 6
        max_cordoned = "2"`)
	c.kubectl("-n", "forge-ml-remediation", "annotate", "lease", "forge-ml-remediator", mlremediator.AnnotationHalted+"-")
	var awaiting []mlremediator.Report
	mlWaitFor(c.ctx, t, 4*time.Minute, "proposals awaiting approval on "+second, func() (string, bool) {
		_, _, rs := cp.snapshot()
		awaiting = awaiting[:0]
		for _, r := range rs {
			if r.Transition == mlremediator.TransitionProposed && r.Reason == mlremediator.ReasonAwaitApproval && r.Action.Subject.Name == second {
				awaiting = append(awaiting, r)
			}
		}
		return fmt.Sprintf("%d awaiting", len(awaiting)), len(awaiting) >= 2
	})
	if u := strings.TrimSpace(c.kubectl("get", "node", second, "-o", "jsonpath={.spec.unschedulable}")); u == "true" {
		t.Fatalf("cordoned %s before any approval", second)
	}
	var approvals []mlremediator.Approval
	for _, r := range awaiting {
		approvals = append(approvals, mlremediator.Approval{ActionID: r.Action.ID, ApprovedBy: "e2e@example.com",
			ApprovedAt: time.Now(), ExpiresAt: time.Now().Add(30 * time.Minute), PolicyDigest: policy.Digest()})
	}
	cp.setWork(mlremediator.Work{Cursor: "approved", Approved: approvals})
	for _, do := range []string{mlremediate.DoCordonNode, mlremediate.DoReplace} {
		mlWaitFor(c.ctx, t, 6*time.Minute, "applied "+do+" on "+second+" after approval", func() (string, bool) {
			_, ok := applied(second, do)
			return "", ok
		})
	}
	mlWaitFor(c.ctx, t, 6*time.Minute, "the run restarted off "+second, func() (string, bool) {
		n := c.trainNode()
		return n, n != "" && n != first && n != second && attemptOf() == attempt0+2
	})
}
