//go:build e2e

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/mldiscover"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/internal/testhost"
)

// rayE2EImage is the Ray image the deploy/ray skill's template runs (CPU).
const rayE2EImage = "rayproject/ray:2.52.0-py311-cpu"

// TestE2ENightlyRaySkillTemplateRunsAQueuedRayJob evaluates the deploy/ray skill's
// template exactly as the skill prints it, installs its two charts (forge's
// tested KubeRay and Kueue, with their tested values) on a REAL k3d cluster,
// applies its queues and RayJob, and proves Kueue admits the RayJob and Ray
// runs it to SUCCEEDED, on CPU. It proves the template's env resolves on the
// head and worker pods (FORGE_RAY_CLUSTER from KubeRay's ray.io/cluster
// label, K8S_NAMESPACE), and pins the skill's claim that Kueue refuses a
// queued RayJob that would outlive its job.
//
//	FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 30m -run TestE2ENightlyRaySkillTemplate ./internal/cli/
//
// The cluster is named uniquely and deleted by that exact name.
func TestE2ENightlyRaySkillTemplateRunsAQueuedRayJob(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster and runs Ray")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireDockerDaemon(t)
	requireK3dImages(t)

	kuberay, _ := mldiscover.TestedChartFor(mldiscover.KindKubeRay)
	kueue, _ := mldiscover.TestedChartFor(mldiscover.KindKueue)
	dir := t.TempDir()
	tmpl := raySkillTemplate(t, dir)

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()

	rayImage := rayE2EImageArchive(ctx, t, dir)

	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-kuberay", "fray")
	name := fmt.Sprintf("fray-%d", time.Now().UnixNano()%1_000_000_000)
	kubeconfig := filepath.Join(dir, "kubeconfig")
	kctx := "k3d-" + name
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

	// The gate's e2e lane creates clusters beside other tests' on one
	// daemon; 180s killed a create there (forge main at 463b77fc7c16).
	createCtx, cancelCreate := context.WithTimeout(ctx, 300*time.Second)
	defer cancelCreate()
	createArgs, createErr := k3dkmsg.AddArgs(append([]string{"cluster", "create", name,
		"--servers", "1", "--agents", "0", "--no-lb",
		"--wait", "--timeout", "240s",
		"--k3s-arg", "--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%@server:*",
		"--k3s-arg", "--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels("cli-k3d-ml-kuberay")...))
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
	kubectl := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "kubectl", append([]string{"--context", kctx}, args...)...).CombinedOutput()
		return string(out), err
	}
	runCluster(ctx, t, nil, "k3d", "image", "import", "-c", name, rayImage)

	// KubeRay first, so Kueue finds the Ray CRDs when it starts (the skill's
	// order). Not helm --wait: a crash-looping controller is reported with
	// its logs.
	available := func(ns, deploy, what string) {
		t.Helper()
		if out, err := kubectl("-n", ns, "wait", deploy, "--for=condition=Available", "--timeout=6m"); err != nil {
			pods, _ := kubectl("-n", ns, "get", "pods", "-o", "wide")
			logs, _ := kubectl("-n", ns, "logs", deploy, "--all-containers", "--tail=40")
			t.Fatalf("%s with the tested values never became Available: %v\n%s\npods:\n%s\nlogs:\n%s", what, err, out, pods, logs)
		}
	}
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kuberay.Name, kuberay.Chart, "--repo", kuberay.Repo, "--version", kuberay.Version,
		"--kube-context", kctx, "--namespace", kuberay.Namespace, "--create-namespace", "-f", tmpl.values(t, "kuberay"))
	available(kuberay.Namespace, "deployment/"+kuberay.Name, "KubeRay "+kuberay.Version)
	// Kueue's controller requests 500m of CPU. The template as printed needs
	// 3.5 (a head, two workers, and KubeRay's 500m submitter), so with the
	// add-ons it asked for 4.3 of the nightly runner's 4: the submitter stayed
	// Pending and the RayJob never ran. The template is what is under test, so
	// the controller asks for less here.
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kueue.Name, kueue.OCI, "--version", kueue.Version,
		"--kube-context", kctx, "--namespace", kueue.Namespace, "--create-namespace", "-f", tmpl.values(t, "kueue"),
		"--set", "controllerManager.manager.resources.requests.cpu=100m")
	available(kueue.Namespace, "deployment/"+kueue.Name+"-controller-manager", "Kueue "+kueue.Version)
	// Kueue's RayJob webhook serves only once its endpoints are ready.
	if out, err := kubectl("-n", kueue.Namespace, "wait", "pods", "--all", "--for=condition=Ready", "--timeout=3m"); err != nil {
		t.Fatalf("Kueue's pods are not Ready: %v\n%s", err, out)
	}

	// The template's objects, into the namespace its Manifests name.
	if out, err := kubectl("create", "namespace", "ml"); err != nil {
		t.Fatalf("create namespace ml: %v\n%s", err, out)
	}
	objects := filepath.Join(dir, "objects.json")
	writeRayJSON(t, objects, map[string]any{"apiVersion": "v1", "kind": "List", "items": tmpl.Objects})
	var applied string
	var err error
	for attempt := 0; attempt < 12; attempt++ { // the webhook may still warm up
		if applied, err = kubectl("-n", "ml", "apply", "-f", objects); err == nil {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if err != nil {
		t.Fatalf("apply the template's objects: %v\n%s", err, applied)
	}

	// Kueue admits it (its Workload is owned by the RayJob) and Ray runs it.
	rayjob := "rayjob/embed-corpus"
	if out, err := kubectl("-n", "ml", "wait", rayjob, "--for=jsonpath={.status.jobStatus}=SUCCEEDED", "--timeout=12m"); err != nil {
		desc, _ := kubectl("-n", "ml", "get", "rayjobs,rayclusters,workloads,pods", "-o", "wide")
		st, _ := kubectl("-n", "ml", "get", rayjob, "-o", "jsonpath={.status}")
		t.Fatalf("the template's RayJob did not succeed: %v\n%s\nstatus: %s\n%s\nunschedulable:\n%s", err, out, st, desc, rayUnschedulable(kubectl, "ml"))
	}
	// The template's env reaches every Ray node, resolved: KubeRay labels the
	// head and worker pods with ray.io/cluster, which reliant_forge.train.ray
	// names the run by (the cluster lives on for ttlSecondsAfterFinished).
	clusterName, err := kubectl("-n", "ml", "get", rayjob, "-o", "jsonpath={.status.rayClusterName}")
	if err != nil || clusterName == "" {
		t.Fatalf("the RayJob names no RayCluster: %v\n%s", err, clusterName)
	}
	podList, err := kubectl("-n", "ml", "get", "pods", "-l", "ray.io/cluster="+clusterName, "-o", "json")
	if err != nil {
		t.Fatalf("list the Ray pods: %v\n%s", err, podList)
	}
	var pods struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct{ Name string } `json:"containers"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(podList), &pods); err != nil {
		t.Fatal(err)
	}
	nodeTypes := map[string]bool{}
	for _, p := range pods.Items {
		nodeType := p.Metadata.Labels["ray.io/node-type"]
		if (nodeType != "head" && nodeType != "worker") || len(p.Spec.Containers) == 0 {
			continue
		}
		// The template's container, by name: Ray pods also have init containers.
		out, err := kubectl("-n", "ml", "exec", p.Metadata.Name, "-c", p.Spec.Containers[0].Name, "--", "printenv", "FORGE_RAY_CLUSTER", "K8S_NAMESPACE")
		if want := clusterName + "\nml\n"; err != nil || out != want {
			t.Errorf("Ray %s pod %s: FORGE_RAY_CLUSTER, K8S_NAMESPACE = %q (err=%v), want %q", nodeType, p.Metadata.Name, out, err, want)
		}
		nodeTypes[nodeType] = true
	}
	if !nodeTypes["head"] || !nodeTypes["worker"] {
		t.Errorf("want a head and a worker pod labelled ray.io/cluster=%s, got %v:\n%s", clusterName, nodeTypes, podList)
	}

	wl, err := kubectl("-n", "ml", "get", "workloads", "-o", "json")
	if err != nil {
		t.Fatalf("list workloads: %v\n%s", err, wl)
	}
	var wls struct {
		Items []struct {
			Metadata struct {
				OwnerReferences []struct{ Kind, Name string } `json:"ownerReferences"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct{ Type, Status string } `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(wl), &wls); err != nil {
		t.Fatal(err)
	}
	admitted := false
	for _, w := range wls.Items {
		for _, o := range w.Metadata.OwnerReferences {
			if o.Kind != "RayJob" || o.Name != "embed-corpus" {
				continue
			}
			for _, c := range w.Status.Conditions {
				admitted = admitted || (c.Type == "Admitted" && c.Status == "True")
			}
		}
	}
	if !admitted {
		t.Errorf("no admitted Kueue Workload owned by RayJob embed-corpus:\n%s", wl)
	}

	// Kueue refuses a queued RayJob that keeps its cluster after the job.
	bad := tmpl.rayJob(t)
	bad["metadata"].(map[string]any)["name"] = "keeps-cluster"
	bad["spec"].(map[string]any)["shutdownAfterJobFinishes"] = false
	badFile := filepath.Join(dir, "bad.json")
	writeRayJSON(t, badFile, bad)
	if out, err := kubectl("-n", "ml", "apply", "--dry-run=server", "-f", badFile); err == nil || !strings.Contains(out, "shutdownAfterJobFinishes") {
		t.Errorf("Kueue admitted a queued RayJob with shutdownAfterJobFinishes = false (err=%v):\n%s", err, out)
	}
}

// rayUnschedulable lists namespace's FailedScheduling events: a pod the node has
// no room for shows only as a RayJob that never starts.
func rayUnschedulable(kubectl func(...string) (string, error), namespace string) string {
	out, _ := kubectl("-n", namespace, "get", "events", "--field-selector", "reason=FailedScheduling",
		"-o", "custom-columns=POD:.involvedObject.name,MESSAGE:.message")
	return out
}

// rayE2EImageArchive pulls the Ray image once on the host (~1 GB) and saves
// its linux/amd64 platform to an archive in dir, which `k3d image import`
// takes. k3d's import of the image by name fails on a host whose docker keeps
// the multi-platform index with one platform pulled ("not a file and couldn't
// be found in the container runtime").
//
// A stopped container created from the image holds it until the test ends: a
// host image no container uses can be removed between the pull and the save
// (`forge storage gc`'s unused images, internal/storage/unusedimages.go). On
// the main gate that left the import with the same "not a file" error. docker
// create pulls the image again should it have gone before the hold.
func rayE2EImageArchive(ctx context.Context, t *testing.T, dir string) string {
	t.Helper()
	testhost.RequireImages(t, rayE2EImage)
	holder := fmt.Sprintf("fray-image-hold-%d", time.Now().UnixNano()%1_000_000_000)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", holder).Run() })
	runCluster(ctx, t, nil, "docker", "create", "--name", holder, "--platform", "linux/amd64", rayE2EImage, "true")
	archive := filepath.Join(dir, "ray.tar")
	runCluster(ctx, t, nil, "docker", "save", "--platform", "linux/amd64", "-o", archive, rayE2EImage)
	return archive
}

// raySkill is the deploy/ray skill's template, evaluated.
type raySkill struct {
	KubeRayValues map[string]any   `json:"kuberay_values"`
	KueueValues   map[string]any   `json:"kueue_values"`
	Objects       []map[string]any `json:"objects"`
}

// raySkillTemplate evaluates the deploy/ray skill's KCL as printed, with
// forge's KCL module: the python block under "## The template" and every
// later KCL block (the template's env names `_obs`, which the inventory
// section defines; KCL resolves a module's names in any order). A block that
// imports the Python SDK (`from reliant_forge`) is Python, not KCL, and is
// skipped.
func raySkillTemplate(t *testing.T, dir string) raySkill {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "templates", "project", "skills", "forge", "deploy", "ray", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "## The template")
	if i < 0 {
		t.Fatal("the deploy/ray skill has no \"## The template\" section")
	}
	var blocks []string
	for rest := src[i:]; ; {
		start := strings.Index(rest, "```python\n")
		if start < 0 {
			break
		}
		rest = rest[start+len("```python\n"):]
		end := strings.Index(rest, "\n```")
		if end < 0 {
			t.Fatal("the deploy/ray skill has an unclosed python block")
		}
		if block := rest[:end]; !strings.Contains(block, "from reliant_forge") {
			blocks = append(blocks, block)
		}
		rest = rest[end+len("\n```"):]
	}
	if len(blocks) == 0 {
		t.Fatal("the deploy/ray skill's template has no python block")
	}
	block := strings.Join(blocks, "\n\n")
	k := filepath.Join(dir, "template.k")
	if err := os.WriteFile(k, []byte(block+`
kuberay_values = [c for c in _ml_stacks[0].training if c.kind == "kuberay"][0].chart.values
kueue_values = _ml_stacks[0].queue.chart.values
objects = [o for m in _manifests for o in m.objects]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := kclrender.Run(dir, k, nil)
	if err != nil {
		t.Fatalf("evaluate the deploy/ray skill's template: %v", err)
	}
	var out raySkill
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Objects) == 0 || out.KubeRayValues == nil || out.KueueValues == nil {
		t.Fatalf("the deploy/ray template did not evaluate to charts and objects (%v):\n%s", err, raw)
	}
	return out
}

// values writes a chart's values from the template as a helm values file.
func (s raySkill) values(t *testing.T, chart string) string {
	t.Helper()
	v := s.KueueValues
	if chart == "kuberay" {
		v = s.KubeRayValues
	}
	path := filepath.Join(t.TempDir(), chart+"-values.json")
	writeRayJSON(t, path, v)
	return path
}

// rayJob is a deep copy of the template's RayJob.
func (s raySkill) rayJob(t *testing.T) map[string]any {
	t.Helper()
	for _, o := range s.Objects {
		if o["kind"] == "RayJob" {
			b, _ := json.Marshal(o)
			var c map[string]any
			_ = json.Unmarshal(b, &c)
			return c
		}
	}
	t.Fatal("the deploy/ray template declares no RayJob")
	return nil
}

func writeRayJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}
