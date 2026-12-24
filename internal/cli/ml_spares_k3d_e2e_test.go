//go:build e2e

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/mldiscover"
	"github.com/reliant-labs/forge/internal/mlrecs"
	"github.com/reliant-labs/forge/internal/testdocker"
)

// mlSparePrepullImage is the image the spare pre-pulls as an image volume:
// busybox 1.36's index digest, the image the run pods use.
const mlSparePrepullImage = "docker.io/library/busybox@sha256:73aaf090f3d85aa34ee199857f03fa3a95c8ede2ffd4cc2cdb5b94e566b11662"

// TestE2ENightlyMLSparesKueuePlaceholderIsPreempted proves decision 29's Kueue
// placeholder (docs/proposals/ml-remediation.md §5.1) against a REAL k3d
// cluster of three fake-GPU nodes (run-ai/fake-gpu-operator), JobSet
// v0.13.0 and Kueue 0.21.0 from its TestedCharts row (its values, with the
// pod and deployment integrations forge.Spares needs added):
//
//   - the forge.Spares render (forge.render of a real MLStack, applied as
//     rendered) holds one whole node with an admitted placeholder pod,
//     its run image pre-pulled as an image volume;
//
//   - a gang JobSet in the same queue whose two pods each need a whole node
//     runs on the other two;
//
//   - after one JobSet node is cordoned and its pod deleted (what the
//     executor's replace does), the JobSet restarts and its pod binds on
//     the spare's node within seconds, preempting the placeholder;
//
//   - the Deployment re-creates the placeholder, which stays Pending, and
//     mlrecs reports spares-depleted from a discovery snapshot.
//
//     FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 30m -run TestE2ENightlyMLSpares ./internal/cli/
//
// The cluster is named uniquely and deleted by that exact name.
func TestE2ENightlyMLSparesKueuePlaceholderIsPreempted(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireDockerDaemon(t)
	requireK3dImages(t)
	chart := requireFakeGPUOperatorChart(t)

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-spares", "fmls")
	name := fmt.Sprintf("fmls-%d", time.Now().UnixNano()%1_000_000_000)
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	kctx := "k3d-" + name
	nodes := []string{"k3d-" + name + "-server-0", "k3d-" + name + "-agent-0", "k3d-" + name + "-agent-1"}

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

	createCtx, cancelCreate := context.WithTimeout(ctx, 240*time.Second)
	defer cancelCreate()
	createArgs, createErr := k3dkmsg.AddArgs(append([]string{"cluster", "create", name,
		"--servers", "1", "--agents", "2", "--no-lb", "--image", jobsetK3sImage,
		"--wait", "--timeout", "200s",
		"--k3s-arg", "--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%@server:*;agent:*",
		"--k3s-arg", "--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%@server:*;agent:*",
		"--k3s-arg", "--disable=runtimes@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels("cli-k3d-ml-spares")...))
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
	apply := func(what, doc string) {
		t.Helper()
		// A webhook can take a moment to serve after its rollout.
		mlWaitFor(ctx, t, 2*time.Minute, what+" applied", func() (string, bool) {
			c := exec.CommandContext(ctx, "kubectl", "--context", kctx, "apply", "-f", "-")
			c.Stdin = strings.NewReader(doc)
			out, err := c.CombinedOutput()
			return string(out), err == nil
		})
	}

	// ── three fake-GPU nodes ──
	for _, n := range nodes {
		kubectl("label", "node", n, "run.ai/simulated-gpu-node-pool=default")
	}
	kubectl("create", "namespace", "gpu-operator")
	kubectl("label", "namespace", "gpu-operator", "pod-security.kubernetes.io/enforce=privileged")
	kubectl("delete", "runtimeclass", "nvidia", "--ignore-not-found")
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", "gpu-operator", chart,
		"--kube-context", kctx, "--namespace", "gpu-operator", "--wait", "--timeout", "8m")
	gpus := 0
	for _, n := range nodes {
		out := mlWaitFor(ctx, t, 5*time.Minute, "nvidia.com/gpu capacity on "+n, func() (string, bool) {
			out, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "get", "node", n,
				"-o", `jsonpath={.status.allocatable.nvidia\.com/gpu}`).Output()
			v, err := strconv.Atoi(strings.TrimSpace(string(out)))
			return string(out), err == nil && v > 0
		})
		gpus, _ = strconv.Atoi(strings.TrimSpace(out))
	}
	t.Logf("each node advertises nvidia.com/gpu=%d", gpus)

	// ── JobSet, then Kueue (so Kueue finds the JobSet CRD at start) ──
	kubectl("apply", "--server-side", "-f", jobsetManifests)
	kubectl("-n", "jobset-system", "rollout", "status", "deployment/jobset-controller-manager", "--timeout", "5m")
	var kueue mldiscover.TestedChart
	for _, c := range mldiscover.TestedCharts {
		if c.Kind == mldiscover.KindKueue {
			kueue = c
		}
	}
	// The TestedCharts row's values, as YAML, with the pod and deployment
	// integrations a Kueue spare needs, and without waitForPodsReady.enable:
	// Kueue 0.21.0's configuration (v1beta2) refuses that field ("strict
	// decoding error: unknown field waitForPodsReady.enable") and the
	// controller crash-loops; the block being present enables it.
	values := filepath.Join(t.TempDir(), "kueue-values.yaml")
	if err := os.WriteFile(values, []byte(`managerConfig:
  mode: structured
  structuredOverrides:
    integrations:
      frameworks: ["batch/job", "jobset.x-k8s.io/jobset", "trainer.kubeflow.org/trainjob", "pod", "deployment"]
    waitForPodsReady:
      timeout: 10m
      blockAdmission: false
      requeuingStrategy: {timestamp: Eviction, backoffLimitCount: 5}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kueue.Name, kueue.OCI, "--version", kueue.Version,
		"--kube-context", kctx, "--namespace", kueue.Namespace, "--create-namespace",
		"-f", values)
	if out, err := exec.CommandContext(ctx, "kubectl", "--context", kctx, "-n", kueue.Namespace, "rollout", "status",
		"deployment/kueue-controller-manager", "--timeout", "8m").CombinedOutput(); err != nil {
		desc, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "-n", kueue.Namespace, "describe", "pods").CombinedOutput()
		logs, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "-n", kueue.Namespace, "logs",
			"deployment/kueue-controller-manager", "--all-containers", "--tail", "80").CombinedOutput()
		t.Fatalf("Kueue %s did not become ready: %v\n%s\n%s\n%s", kueue.Version, err, out, desc, logs)
	}

	// ── quota for every GPU, one queue ──
	kubectl("create", "namespace", "research")
	kubectl("label", "namespace", "research", "pod-security.kubernetes.io/enforce=restricted", "pod-security.kubernetes.io/enforce-version=latest")
	apply("the queues", fmt.Sprintf(`apiVersion: kueue.x-k8s.io/v1beta2
kind: ResourceFlavor
metadata: {name: gpu}
---
apiVersion: kueue.x-k8s.io/v1beta2
kind: ClusterQueue
metadata: {name: gpus}
spec:
  namespaceSelector: {}
  resourceGroups:
  - coveredResources: ["nvidia.com/gpu"]
    flavors:
    - name: gpu
      resources:
      - {name: "nvidia.com/gpu", nominalQuota: %d}
---
apiVersion: kueue.x-k8s.io/v1beta2
kind: LocalQueue
metadata: {name: research, namespace: research}
spec: {clusterQueue: gpus}
`, 3*gpus))

	// ── the rendered spare, applied as forge renders it ──
	spareObjs := renderMLSpare(t, kctx, gpus, true)
	list, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": spareObjs})
	apply("the rendered spare", string(list))
	sparePods := func(phase string) []string {
		out, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "-n", "research", "get", "pods",
			"-l", "forge.dev/spare=true", "--field-selector", "status.phase="+phase,
			"-o", `jsonpath={range .items[*]}{.metadata.name}={.spec.nodeName}{"\n"}{end}`).Output()
		return strings.Fields(string(out))
	}
	held := mlWaitFor(ctx, t, 5*time.Minute, "the spare placeholder Running", func() (string, bool) {
		p := sparePods("Running")
		return strings.Join(p, " "), len(p) == 1
	})
	_, spareNode, _ := strings.Cut(held, "=")
	t.Logf("the spare holds %s", spareNode)
	if wl := kubectl("-n", "research", "get", "workloads", "-o",
		`jsonpath={range .items[*]}{.spec.priorityClassRef.name}:{.status.admission.clusterQueue}{"\n"}{end}`); !strings.Contains(wl, "forge-ml-spare:gpus") {
		t.Errorf("no Kueue workload of the spare admitted in ClusterQueue gpus at WorkloadPriorityClass forge-ml-spare:\n%s", wl)
	}

	// ── a gang JobSet that fits only beside the spare ──
	apply("the JobSet", fmt.Sprintf(`apiVersion: jobset.x-k8s.io/v1alpha2
kind: JobSet
metadata:
  name: train
  namespace: research
  labels: {kueue.x-k8s.io/queue-name: research}
spec:
  failurePolicy: {maxRestarts: 3}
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
            terminationGracePeriodSeconds: 1
            containers:
            - name: train
              image: busybox:1.36
              command: ["sleep", "3600"]
              securityContext:
                runAsNonRoot: true
                runAsUser: 65535
                allowPrivilegeEscalation: false
                capabilities: {drop: ["ALL"]}
                seccompProfile: {type: RuntimeDefault}
              resources:
                limits: {nvidia.com/gpu: %d}
`, gpus))
	trainPods := func() map[string]string {
		out, _ := exec.CommandContext(ctx, "kubectl", "--context", kctx, "-n", "research", "get", "pods",
			"-l", "jobset.sigs.k8s.io/jobset-name=train", "--field-selector", "status.phase=Running",
			"-o", `jsonpath={range .items[*]}{.metadata.name}={.spec.nodeName}{"\n"}{end}`).Output()
		m := map[string]string{}
		for _, l := range strings.Fields(string(out)) {
			pod, node, _ := strings.Cut(l, "=")
			m[pod] = node
		}
		return m
	}
	var running map[string]string
	mlWaitFor(ctx, t, 5*time.Minute, "2 running JobSet pods", func() (string, bool) {
		running = trainPods()
		return fmt.Sprint(running), len(running) == 2
	})
	var victimPod, victimNode string
	for pod, node := range running {
		if node == spareNode {
			t.Fatalf("a JobSet pod runs on the spare's node %s: %v", spareNode, running)
		}
		victimPod, victimNode = pod, node
	}

	// All three nodes' GPUs are occupied. Change the rendered template to
	// the init-container fallback: the controller must release the old spare
	// before its replacement can schedule. Running also proves restricted
	// admission and successful non-root execution of the prepull init.
	fallback := renderMLSpare(t, kctx, gpus, false)
	list, _ = json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": fallback})
	apply("the fallback spare update", string(list))
	kubectl("-n", "research", "rollout", "status", "deployment/forge-ml-spare-research", "--timeout", "3m")
	mlWaitFor(ctx, t, time.Minute, "the updated spare Running on the released node", func() (string, bool) {
		p := sparePods("Running")
		return strings.Join(p, " "), len(p) == 1 && strings.HasSuffix(p[0], "="+spareNode)
	})

	// ── what the executor's replace does: cordon, delete the pod ──
	kubectl("cordon", victimNode)
	start := time.Now()
	kubectl("-n", "research", "delete", "pod", victimPod, "--wait=false")
	landed := mlWaitFor(ctx, t, 2*time.Minute, "a JobSet pod Running on the spare's node "+spareNode, func() (string, bool) {
		running = trainPods()
		n := 0
		onSpare := false
		for _, node := range running {
			if node == victimNode {
				return fmt.Sprint(running), false
			}
			if node == spareNode {
				onSpare = true
			}
			n++
		}
		return fmt.Sprint(running), n == 2 && onSpare
	})
	took := time.Since(start)
	t.Logf("the restarted JobSet runs on %s %s after the delete: %s", spareNode, took.Round(time.Second), landed)
	if took > time.Minute {
		t.Errorf("the restarted pod took %s to run on the spare's node; the proposal promises seconds", took.Round(time.Second))
	}
	if r := strings.TrimSpace(kubectl("-n", "research", "get", "jobset", "train", "-o", "jsonpath={.status.restarts}")); r != "1" {
		t.Logf("JobSet restarts = %q", r)
	}

	// ── the placeholder is re-created, and stays Pending ──
	mlWaitFor(ctx, t, time.Minute, "the spare re-created Pending", func() (string, bool) {
		r, p := sparePods("Running"), sparePods("Pending")
		return fmt.Sprintf("running=%v pending=%v", r, p), len(r) == 0 && len(p) == 1
	})
	// Staying Pending is the claim, so hold it for 15s and look throughout.
	for hold := time.Now().Add(15 * time.Second); time.Now().Before(hold); {
		if r, p := sparePods("Running"), sparePods("Pending"); len(r) != 0 || len(p) != 1 {
			t.Errorf("the re-created spare did not stay Pending: running=%v pending=%v", r, p)
			break
		}
		time.Sleep(3 * time.Second)
	}
	t.Logf("pending spare: %s", kubectl("-n", "research", "get", "pods", "-l", "forge.dev/spare=true", "-o", "wide"))

	// ── discovery sees it: spares-depleted ──
	snap := mlDiscoverSnapshot(ctx, t, kctx)
	var depleted *mlrecs.Finding
	findings := mlrecs.Evaluate(snap, mldiscover.Discover(snap), mlrecs.Options{})
	for i := range findings {
		if findings[i].ID == "spares-depleted" {
			depleted = &findings[i]
		}
	}
	if depleted == nil || !strings.Contains(strings.Join(depleted.Evidence, "\n"), "Deployment/research/forge-ml-spare-research") {
		t.Errorf("spares-depleted did not fire for forge-ml-spare-research: %+v", depleted)
	}
}

// renderMLSpare renders a forge.MLStack on kctx adopting Kueue with one
// Kueue spare (queue research, one node of gpus, pre-pulling
// mlSparePrepullImage) and returns the spare's objects from manifests.
func renderMLSpare(t *testing.T, kctx string, gpus int, imageVolume bool) []map[string]any {
	t.Helper()
	dir := t.TempDir()
	src := fmt.Sprintf(`import forge

_c = forge.ClusterTarget {cluster = %q, namespace = "research"}

output = forge.render(forge.Bundle {
    project = "spares", env = "e2e", cluster_target = _c
    ml_stacks = [forge.MLStack {
        cluster = _c
        accelerators = [forge.Accelerators {vendor = "nvidia"}]
        queue = forge.Adopt {kind = "kueue", namespace = "kueue-system"}
        spares = [forge.Spares {queue = "research", nodes = 1, gpus_per_node = %d, prepull = True, image = %q, image_volume = %s}]
    }]
})
`, kctx, gpus, mlSparePrepullImage, map[bool]string{true: "True", false: "False"}[imageVolume])
	if err := os.WriteFile(filepath.Join(dir, "main.k"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	kclplugin.Register()
	out, err := kclrender.Run(dir, dir, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc struct {
		Output struct {
			Manifests []map[string]any `json:"manifests"`
		} `json:"output"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	var objs []map[string]any
	for _, m := range doc.Output.Manifests {
		md, _ := m["metadata"].(map[string]any)
		labels, _ := md["labels"].(map[string]any)
		if labels["forge.dev/component"] == "ml-spare" {
			objs = append(objs, m)
		}
	}
	if len(objs) != 3 {
		t.Fatalf("the render has %d spare objects, want WorkloadPriorityClass, PriorityClass and Deployment: %v", len(objs), objs)
	}
	return objs
}
