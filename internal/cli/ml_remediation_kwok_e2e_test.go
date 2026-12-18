//go:build e2e

package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/mlremediator"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// KWOK (sigs.k8s.io/kwok) at a pinned release: a controller that keeps fake
// Nodes Ready and moves the Pods bound to them through their lifecycle
// (stage-fast), with no kubelet and no container.
const (
	kwokVersion   = "v0.6.1"
	kwokManifests = "https://github.com/kubernetes-sigs/kwok/releases/download/" + kwokVersion + "/kwok.yaml"
	kwokStages    = "https://github.com/kubernetes-sigs/kwok/releases/download/" + kwokVersion + "/stage-fast.yaml"
	// The scale (docs/proposals/ml-remediation.md §6, "Scale"): 500 fake GPU
	// nodes in one pool, a one-pod run on 200 of them, 100 of those faulty
	// at once.
	kwokNodes, kwokRuns, kwokBad = 500, 200, 100
	kwokPool                     = "kwok-h100"
)

// TestE2ENightlyMLRemediationKWOKScale runs the executor's image in mode act
// on a k3d cluster that also holds 500 KWOK GPU nodes (8 nvidia.com/gpu
// each, pool kwok-h100) with a one-pod JobSet on 200 of them, against the
// stub control plane, and proves the guardrails at fleet scale:
//
//  1. 100 nodes hosting runs go bad at once (an xid-drain-node signal for
//     each, as a bad driver rollout would raise): the executor cordons
//     exactly max_cordoned (10% of 500: 50) and never more, at any sample;
//     the other 50 are reported suppressed (max_cordoned), with their runs'
//     actions (cordon_suppressed);
//  2. each of the 50 cordoned nodes' runs is replaced: its pod deleted,
//     JobSet restarts it as restart-attempt 1 on another KWOK node, and
//     resume is reported applied once it runs;
//  3. the budget (max_actions_per_hour 1000) is not what stopped it: the
//     executor is not halted.
//
// It logs the time to the 50th cordon and to the 50th resume. Nightly only
// (TestE2ENightly*: the nightly workflow, never the PR shards): it pulls the
// KWOK, JobSet and fake-gpu-operator releases and runs for ~10 minutes.
//
//	FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 50m -run TestE2ENightlyMLRemediationKWOKScale ./internal/cli/
func TestE2ENightlyMLRemediationKWOKScale(t *testing.T) {
	c := newMLRCluster(t, "fmlk", 0)
	c.kubectl("apply", "-f", kwokManifests)
	c.kubectl("apply", "-f", kwokStages)
	// stage-fast completes a Job's pods at once; a training run's pods run
	// until something stops them. And it deletes a deleted pod outright,
	// finalizers and all, where a kubelet would first fail it (exit 137): the
	// Job would then replace the pod within the same attempt instead of
	// failing, and JobSet would never restart the gang. kwokRunStages make a
	// KWOK pod die as a kubelet's does.
	c.kubectl("delete", "stages.kwok.x-k8s.io", "pod-complete")
	stages := filepath.Join(t.TempDir(), "stages.yaml")
	if err := os.WriteFile(stages, []byte(kwokRunStages), 0o600); err != nil {
		t.Fatal(err)
	}
	c.kubectl("apply", "-f", stages)
	c.kubectl("-n", "kube-system", "rollout", "status", "deployment/kwok-controller", "--timeout", "5m")

	// ── the fleet: 500 fake GPU nodes, a run on 200 of them ──
	dir := t.TempDir()
	var nodes []map[string]any
	for i := range kwokNodes {
		name := fmt.Sprintf("kwok-gpu-%03d", i)
		res := map[string]any{"cpu": "64", "memory": "512Gi", "pods": "110", "nvidia.com/gpu": "8"}
		nodes = append(nodes, map[string]any{
			"apiVersion": "v1", "kind": "Node",
			"metadata": map[string]any{
				"name":        name,
				"annotations": map[string]string{"kwok.x-k8s.io/node": "fake", "node.alpha.kubernetes.io/ttl": "0"},
				"labels": map[string]string{"type": "kwok", "karpenter.sh/nodepool": kwokPool, "kubernetes.io/hostname": name,
					"kubernetes.io/os": "linux", "kubernetes.io/arch": "amd64"},
			},
			"spec":   map[string]any{"taints": []any{map[string]string{"key": "kwok.x-k8s.io/node", "value": "fake", "effect": "NoSchedule"}}},
			"status": map[string]any{"allocatable": res, "capacity": res},
		})
	}
	applyList(t, c, filepath.Join(dir, "nodes.json"), nodes)
	mlWaitFor(c.ctx, t, 5*time.Minute, fmt.Sprintf("%d KWOK nodes Ready", kwokNodes), func() (string, bool) {
		ready := 0
		for _, line := range strings.Split(c.kubectl("get", "nodes", "-l", "type=kwok", "--no-headers"), "\n") {
			if f := strings.Fields(line); len(f) > 1 && f[1] == "Ready" {
				ready++
			}
		}
		return fmt.Sprintf("%d ready", ready), ready == kwokNodes
	})
	var runs []map[string]any
	for i := range kwokRuns {
		runs = append(runs, kwokRun(fmt.Sprintf("run-%03d", i)))
	}
	applyList(t, c, filepath.Join(dir, "runs.json"), runs)
	podNodes := func(attempt string) map[string]string { // run -> node, for running pods of attempt
		out := map[string]string{}
		for _, line := range strings.Split(c.kubectl("-n", "research", "get", "pods", "-l", "forge-e2e=kwok,jobset.sigs.k8s.io/restart-attempt="+attempt,
			"--field-selector", "status.phase=Running", "-o",
			`jsonpath={range .items[*]}{.metadata.labels.jobset\.sigs\.k8s\.io/jobset-name}{" "}{.spec.nodeName}{"\n"}{end}`), "\n") {
			if f := strings.Fields(line); len(f) == 2 {
				out[f[0]] = f[1]
			}
		}
		return out
	}
	var placed map[string]string
	mlWaitFor(c.ctx, t, 10*time.Minute, fmt.Sprintf("%d runs running on KWOK nodes", kwokRuns), func() (string, bool) {
		placed = podNodes("0")
		phases := c.kubectl("-n", "research", "get", "pods", "-l", "forge-e2e=kwok", "-o", `jsonpath={range .items[*]}{.status.phase}{" "}{end}`)
		return fmt.Sprintf("%d running; phases %s", len(placed), kwokTally(phases)), len(placed) == kwokRuns
	})
	t.Logf("%d KWOK nodes Ready, %d runs placed", kwokNodes, kwokRuns)

	// ── 100 nodes hosting runs go bad at once ──
	cp := startMLRStubCP(t)
	policy := c.applyExecutor(t, cp.URL, `mode = "act"
        namespaces = ["research"]
        rules = [forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}]
        max_actions_per_hour = 1000
        max_cordoned = "10%"`)
	if policy.Mode != "act" {
		t.Fatalf("rendered policy = %+v", policy)
	}
	mlWaitFor(c.ctx, t, 3*time.Minute, "the executor's first pull", func() (string, bool) {
		_, pulls, _ := cp.snapshot()
		return fmt.Sprintf("pulls %d", pulls), pulls > 0
	})
	bad := map[string]bool{}
	var signals []mlremediator.Signal
	for i := range kwokRuns {
		node := placed[fmt.Sprintf("run-%03d", i)]
		if len(bad) == kwokBad {
			break
		}
		if node != "" && !bad[node] {
			bad[node] = true
			signals = append(signals, mlremediator.Signal{FindingID: "xid-drain-node/" + c.kctx + "/" + node,
				RuleID: "xid-drain-node", Node: node, ObservedAt: time.Now()})
		}
	}
	start := time.Now()
	cp.setWork(mlremediator.Work{Cursor: "driver-rollout", Signals: signals})

	reports := func(do, transition, reason string) int {
		_, _, rs := cp.snapshot()
		seen := map[string]bool{}
		for _, r := range rs {
			if r.Action.Do == do && r.Transition == transition && (reason == "" || r.Reason == reason) && bad[r.Action.Subject.Name] {
				seen[r.Action.ID] = true
			}
		}
		return len(seen)
	}
	limit := kwokNodes / 10
	maxCordoned := 0
	cordonedNow := func() int {
		n := countLines(c.kubectl("get", "nodes", "-l", "type=kwok", "-o",
			`jsonpath={range .items[?(@.spec.unschedulable==true)]}{.metadata.name}{"\n"}{end}`))
		maxCordoned = max(maxCordoned, n)
		return n
	}
	mlWaitFor(c.ctx, t, 10*time.Minute, fmt.Sprintf("%d cordons applied and %d suppressed for max_cordoned", limit, kwokBad-limit), func() (string, bool) {
		cordoned := cordonedNow()
		applied, suppressed := reports(mlremediate.DoCordonNode, mlremediator.TransitionApplied, ""),
			reports(mlremediate.DoCordonNode, mlremediator.TransitionSuppressed, mlremediate.SuppressedMaxCordoned)
		return fmt.Sprintf("%d cordoned, %d applied, %d suppressed", cordoned, applied, suppressed),
			applied == limit && suppressed == kwokBad-limit
	})
	t.Logf("%d cordons applied in %s", limit, time.Since(start).Round(time.Second))
	mlWaitFor(c.ctx, t, 10*time.Minute, fmt.Sprintf("%d runs replaced and resumed", limit), func() (string, bool) {
		cordonedNow()
		replaced, resumed := reports(mlremediate.DoReplace, mlremediator.TransitionApplied, ""), reports(mlremediate.DoResume, mlremediator.TransitionApplied, "")
		return fmt.Sprintf("%d replaced, %d resumed", replaced, resumed), replaced == limit && resumed == limit
	})
	t.Logf("%d runs replaced and resumed in %s", limit, time.Since(start).Round(time.Second))

	// Never past max_cordoned, a few plan cycles after the last action.
	// forge:lint-disable-next-line forge-test-fixed-sleep: proving an absence (no 51st cordon follows); there is no event to wait for
	time.Sleep(20 * time.Second)
	if n := cordonedNow(); n != limit || maxCordoned != limit {
		t.Errorf("cordoned %d now, %d at most; want exactly max_cordoned %d", n, maxCordoned, limit)
	}
	if got := reports(mlremediate.DoReplace, mlremediator.TransitionSuppressed, mlremediate.SuppressedCordonSuppressed); got != kwokBad-limit {
		t.Errorf("%d replaces suppressed with their cordon, want %d", got, kwokBad-limit)
	}
	moved := podNodes("1")
	if len(moved) != limit {
		t.Errorf("%d runs restarted as restart-attempt 1, want %d", len(moved), limit)
	}
	for run, node := range moved {
		if was := placed[run]; node == was || !bad[was] {
			t.Errorf("run %s restarted on %s, was on %s", run, node, was)
		}
		if u := strings.TrimSpace(c.kubectl("get", "node", node, "-o", "jsonpath={.spec.unschedulable}")); u == "true" {
			t.Errorf("run %s restarted on cordoned node %s", run, node)
		}
	}
	if h := strings.TrimSpace(c.kubectl("-n", "forge-ml-remediation", "get", "lease", "forge-ml-remediator",
		"-o", `jsonpath={.metadata.annotations.forge\.dev/remediation-halted}`)); h != "" {
		t.Errorf("the executor halted: %s", h)
	}
}

// kwokRunStages replace stage-fast's pod-delete: a deleted Running or Pending
// pod first turns Failed with its containers terminated (exit 137), then is
// deleted once its finalizers are gone (the Job controller removes its
// tracking finalizer after it counts the failure).
const kwokRunStages = `apiVersion: kwok.x-k8s.io/v1alpha1
kind: Stage
metadata:
  name: pod-kill
spec:
  resourceRef: {apiGroup: v1, kind: Pod}
  selector:
    matchExpressions:
    - {key: .metadata.deletionTimestamp, operator: Exists}
    - {key: .status.phase, operator: In, values: [Running, Pending]}
  next:
    statusSubresource: status
    statusTemplate: |
      phase: Failed
      conditions:
      - type: Ready
        status: "False"
        lastTransitionTime: {{ Now }}
      containerStatuses:
      {{ range .spec.containers }}
      - name: {{ .name }}
        image: {{ .image }}
        ready: false
        restartCount: 0
        state:
          terminated:
            exitCode: 137
            reason: Error
            startedAt: {{ Now }}
            finishedAt: {{ Now }}
      {{ end }}
---
apiVersion: kwok.x-k8s.io/v1alpha1
kind: Stage
metadata:
  name: pod-delete
spec:
  resourceRef: {apiGroup: v1, kind: Pod}
  selector:
    matchExpressions:
    - {key: .metadata.deletionTimestamp, operator: Exists}
    - {key: .status.phase, operator: NotIn, values: [Running, Pending]}
  next:
    statusSubresource: status
    delete: true
`

// kwokRun is a one-pod JobSet in research that takes a whole KWOK node
// (8 GPUs, so one run per node) and restarts on a replace.
func kwokRun(name string) map[string]any {
	pod := map[string]any{
		"metadata": map[string]any{"labels": map[string]string{"forge-e2e": "kwok"}},
		"spec": map[string]any{
			"nodeSelector":                  map[string]string{"type": "kwok"},
			"tolerations":                   []any{map[string]string{"key": "kwok.x-k8s.io/node", "operator": "Exists", "effect": "NoSchedule"}},
			"terminationGracePeriodSeconds": 1,
			"containers": []any{map[string]any{"name": "train", "image": "busybox:1.36",
				"resources": map[string]any{"limits": map[string]string{"nvidia.com/gpu": "8"}}}},
		},
	}
	return map[string]any{
		"apiVersion": "jobset.x-k8s.io/v1alpha2", "kind": "JobSet",
		"metadata": map[string]any{"name": name, "namespace": "research", "labels": map[string]string{"forge-e2e": "kwok"}},
		"spec": map[string]any{
			"failurePolicy": map[string]any{"maxRestarts": 5},
			"replicatedJobs": []any{map[string]any{"name": "workers", "replicas": 1, "template": map[string]any{
				"spec": map[string]any{"parallelism": 1, "completions": 1, "backoffLimit": 0, "template": pod}}}},
		},
	}
}

// applyList applies items as one kubectl List from path, server-side so a
// few hundred objects go in one request.
func applyList(t *testing.T, c *mlrCluster, path string, items []map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": items})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	mlWaitFor(c.ctx, t, 3*time.Minute, "kubectl apply "+filepath.Base(path), func() (string, bool) {
		out, err := exec.CommandContext(c.ctx, "kubectl", "--context", c.kctx, "apply", "--server-side", "-f", path).CombinedOutput()
		return lastLines(string(out), 3), err == nil
	})
}

func countLines(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// kwokTally counts the words of s: "Pending ×3 Running ×197".
func kwokTally(s string) string {
	n := map[string]int{}
	var order []string
	for _, f := range strings.Fields(s) {
		if n[f] == 0 {
			order = append(order, f)
		}
		n[f]++
	}
	var out []string
	for _, f := range order {
		out = append(out, fmt.Sprintf("%s ×%d", f, n[f]))
	}
	return strings.Join(out, " ")
}
