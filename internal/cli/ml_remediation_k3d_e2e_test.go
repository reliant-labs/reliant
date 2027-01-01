//go:build e2e

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// jobsetManifests is JobSet's release manifest, applied server-side.
const jobsetManifests = "https://github.com/kubernetes-sigs/jobset/releases/download/v0.13.0/manifests.yaml"

// jobsetK3sImage is the k3s every cluster that applies jobsetManifests runs, pinned rather than
// k3d's default: JobSet v0.13.0's CRD has a CEL rule on templates' metadata.namespace that
// k3s v1.31's API server rejects ("undefined field 'namespace'"), and v1.31.5 is k3d v5.8.3's
// default, the k3d GitHub's runners install. Every nightly since these tests landed
// (forge#3474, 2026-12-09) failed there on that CRD.
const jobsetK3sImage = "rancher/k3s:v1.35.5-k3s1"

// TestE2ENightlyMLRemediationPlanAgainstFakeGPUs runs the built forge binary's
// `forge ml remediation plan --context <k3d> --json` against a REAL k3d
// cluster of two fake-GPU nodes (run-ai/fake-gpu-operator, as
// TestE2ENightlyMLDiscoverAgainstFakeGPUs) running a JobSet, and proves:
//
//   - healthy: exit 0, no action;
//
//   - after a GPUProblem=True condition is planted on the JobSet's node:
//     exit 1, a proposed cordon_node for that node, replace and resume
//     naming the JobSet's UID and restart attempt, every command carrying
//     --context;
//
//   - the cluster is unchanged afterwards: the node is still schedulable and
//     the JobSet's pods still run.
//
//     FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 30m -run TestE2ENightlyMLRemediationPlan ./internal/cli/
//
// The cluster is named uniquely and deleted by that exact name.
func TestE2ENightlyMLRemediationPlanAgainstFakeGPUs(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireDockerDaemon(t)
	requireK3dImages(t)
	chart := requireFakeGPUOperatorChart(t)
	forgeBin := buildforgeBinary(t)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()

	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-remediation", "fmlr")
	name := fmt.Sprintf("fmlr-%d", time.Now().UnixNano()%1_000_000_000)
	kubeconfig := t.TempDir() + "/kubeconfig"
	kctx := "k3d-" + name
	server, agent := "k3d-"+name+"-server-0", "k3d-"+name+"-agent-0"

	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = withKubeconfigLock(func() error {
			out, err := exec.CommandContext(cleanup, "k3d", "cluster", "delete", name).CombinedOutput()
			t.Logf("cleanup: k3d cluster delete %s: err=%v\n%s", name, err, out)
			return err
		})
		for attempt := 0; attempt < 4; attempt++ {
			ids, _ := exec.CommandContext(cleanup, "docker", "ps", "-aq", "--filter", "label=k3d.cluster="+name).Output()
			left := strings.Fields(string(ids))
			if len(left) == 0 {
				break
			}
			_ = exec.CommandContext(cleanup, "docker", append([]string{"rm", "-fv"}, left...)...).Run()
			time.Sleep(5 * time.Second)
		}
		_ = exec.CommandContext(cleanup, "docker", "volume", "rm", "k3d-"+name+"-images").Run()
		_ = exec.CommandContext(cleanup, "docker", "network", "rm", "k3d-"+name).Run()
	})

	createCtx, cancelCreate := context.WithTimeout(ctx, 180*time.Second)
	defer cancelCreate()
	createArgs, createErr := k3dkmsg.AddArgs(append([]string{"cluster", "create", name,
		"--servers", "1", "--agents", "1", "--no-lb", "--image", jobsetK3sImage,
		"--wait", "--timeout", "150s",
		"--k3s-arg", "--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%@server:*;agent:*",
		"--k3s-arg", "--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%@server:*;agent:*",
		"--k3s-arg", "--disable=runtimes@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels("cli-k3d-ml-remediation")...))
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "k3d", createArgs...).Run()
	}
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "k3d", "kubeconfig", "write", name,
			"--output", kubeconfig, "--overwrite", "--kubeconfig-switch-context=false").Run()
	}
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "kubectl", "--kubeconfig", kubeconfig, "--context", kctx,
			"--request-timeout=20s", "get", "--raw", "/readyz").Run()
	}
	if createErr != nil {
		if e2eToolsRequired() {
			t.Fatalf("a k3d cluster did not come up with a reachable API server (%v)", createErr)
		}
		t.Skipf("skipped: a k3d cluster did not come up with a reachable API server (%v); see internal/k3dkmsg", createErr)
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	kubectl := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "kubectl", append([]string{"--context", kctx}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}

	// Two fake-GPU nodes in one pool, so cordoning one is not the last.
	for _, n := range []string{server, agent} {
		kubectl("label", "node", n, "run.ai/simulated-gpu-node-pool=default")
	}
	kubectl("create", "namespace", "gpu-operator")
	kubectl("label", "namespace", "gpu-operator", "pod-security.kubernetes.io/enforce=privileged")
	kubectl("delete", "runtimeclass", "nvidia", "--ignore-not-found")
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", "gpu-operator", chart,
		"--kube-context", kctx, "--namespace", "gpu-operator", "--wait", "--timeout", "8m")
	for _, n := range []string{server, agent} {
		mlWaitFor(ctx, t, 5*time.Minute, "nvidia.com/gpu capacity on "+n, func() (string, bool) {
			out, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "get", "node", n,
				"-o", `jsonpath={.status.capacity.nvidia\.com/gpu}`).Output()
			v, err := strconv.Atoi(strings.TrimSpace(string(out)))
			return string(out), err == nil && v > 0
		})
	}

	// JobSet, and a tiny CPU JobSet pinned to the server node.
	kubectl("apply", "--server-side", "-f", jobsetManifests)
	kubectl("-n", "jobset-system", "rollout", "status", "deployment/jobset-controller-manager", "--timeout", "5m")
	js := `apiVersion: jobset.x-k8s.io/v1alpha2
kind: JobSet
metadata: {name: train, namespace: default}
spec:
  replicatedJobs:
  - name: workers
    replicas: 1
    template:
      spec:
        parallelism: 2
        completions: 2
        backoffLimit: 0
        template:
          spec:
            nodeSelector: {kubernetes.io/hostname: ` + server + `}
            terminationGracePeriodSeconds: 1
            containers:
            - name: sleep
              image: busybox:1.36
              command: ["sleep", "3600"]
`
	// The JobSet webhook can take a moment to serve after the rollout.
	mlWaitFor(ctx, t, 2*time.Minute, "the JobSet applied", func() (string, bool) {
		c := exec.CommandContext(ctx, "kubectl", "--context", kctx, "apply", "-f", "-")
		c.Stdin = strings.NewReader(js)
		out, err := c.CombinedOutput()
		return string(out), err == nil
	})
	jsUID := strings.TrimSpace(kubectl("get", "jobset", "train", "-o", "jsonpath={.metadata.uid}"))
	mlWaitFor(ctx, t, 5*time.Minute, "2 running JobSet pods", func() (string, bool) {
		out, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "get", "pods",
			"-l", "jobset.sigs.k8s.io/jobset-name=train", "--field-selector", "status.phase=Running", "-o", "name").Output()
		return string(out), len(strings.Fields(string(out))) == 2
	})
	attempt := strings.TrimSpace(kubectl("get", "pods", "-l", "jobset.sigs.k8s.io/jobset-name=train",
		"-o", `jsonpath={.items[0].metadata.labels.jobset\.sigs\.k8s\.io/restart-attempt}`))

	plan := func() (MLRemediationPlanDocument, int, string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, forgeBin, "ml", "remediation", "plan", "--context", kctx, "--json")
		cmd.Dir = t.TempDir() // outside any forge project
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		code := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatalf("run forge: %v", err)
		}
		var doc MLRemediationPlanDocument
		if jerr := json.Unmarshal(out, &doc); jerr != nil {
			t.Fatalf("not a document (exit %d): %v\n%s\nstderr: %s", code, jerr, out, stderr.String())
		}
		return doc, code, string(out)
	}

	// ── healthy: nothing to do ──
	doc, code, raw := plan()
	if code != 0 || len(doc.Actions) != 0 {
		t.Fatalf("healthy cluster: exit %d, actions %d, want 0 and none:\n%s", code, len(doc.Actions), raw)
	}
	if doc.PolicySource != "default" || doc.NodesRead != 2 {
		t.Errorf("policy_source %s, nodes_read %d", doc.PolicySource, doc.NodesRead)
	}

	// ── plant the fault ──
	patch := fmt.Sprintf(`{"status":{"conditions":[{"type":"GPUProblem","status":"True","reason":"XidCritical","message":"forge e2e","lastHeartbeatTime":%q,"lastTransitionTime":%q}]}}`,
		time.Now().UTC().Format(time.RFC3339), time.Now().UTC().Format(time.RFC3339))
	kubectl("patch", "node", server, "--subresource=status", "--type=strategic", "-p", patch)

	doc, code, raw = plan()
	t.Logf("plan after the fault (exit %d):\n%s", code, raw)
	if code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	var cordon, replace, resume *mlremediate.Action
	for i := range doc.Actions {
		a := &doc.Actions[i]
		if a.Subject.Name != server || a.State != mlremediate.StateProposed {
			continue
		}
		switch a.Do {
		case mlremediate.DoCordonNode:
			cordon = a
		case mlremediate.DoReplace:
			replace = a
		case mlremediate.DoResume:
			resume = a
		}
		for _, c := range a.Commands {
			if !strings.Contains(c, "--context "+kctx) {
				t.Errorf("command without --context %s: %s", kctx, c)
			}
		}
	}
	if cordon == nil || replace == nil || resume == nil {
		t.Fatalf("want proposed cordon_node, replace, resume on %s; got %+v", server, doc.Actions)
	}
	wantAttempt, _ := strconv.Atoi(attempt)
	for _, a := range []*mlremediate.Action{replace, resume} {
		if a.Run == nil || a.Run.UID != jsUID || a.Run.Attempt != wantAttempt || a.Run.Name != "train" {
			t.Errorf("%s run = %+v, want JobSet train uid %s attempt %d", a.Do, a.Run, jsUID, wantAttempt)
		}
	}
	if len(replace.Pods) != 2 {
		t.Errorf("replace pods = %v, want the 2 JobSet pods", replace.Pods)
	}

	// ── the cluster is unchanged ──
	if u := strings.TrimSpace(kubectl("get", "node", server, "-o", "jsonpath={.spec.unschedulable}")); u == "true" {
		t.Errorf("the plan cordoned %s", server)
	}
	if a := strings.TrimSpace(kubectl("get", "node", server, "-o", `jsonpath={.metadata.annotations.forge\.dev/remediation}`)); a != "" {
		t.Errorf("the plan annotated %s: %s", server, a)
	}
	running := kubectl("get", "pods", "-l", "jobset.sigs.k8s.io/jobset-name=train", "--field-selector", "status.phase=Running", "-o", "name")
	if len(strings.Fields(running)) != 2 {
		t.Errorf("the JobSet's pods changed: %q", running)
	}
}
