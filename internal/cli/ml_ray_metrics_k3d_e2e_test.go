//go:build e2e

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/mldiscover"
	"github.com/reliant-labs/forge/internal/otelcoltest"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/pkg/obsbuiltin"
	"github.com/reliant-labs/forge/pkg/telemetry"
	"github.com/reliant-labs/forge/pkg/telemetry/collector"
	"github.com/reliant-labs/forge/pkg/testkit"
)

// TestE2ENightlyRayMetricsSkillScrapesALiveRay runs forge's tested KubeRay chart and
// a Ray 2.52 cluster (a head and a worker) on a REAL k3d cluster, gives it
// work (tasks, an actor, objects, a Ray Serve app with traffic, and a RayJob
// that runs to completion), and proves the deploy/ray skill's "Metrics" as
// printed:
//
//	FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 40m -run TestE2ENightlyRayMetricsSkill ./internal/cli/
//
// Its Ray selector selects exactly the cluster's head and worker, and every
// Ray container declares the port it scrapes (8080, named metrics). Its
// operator selector selects the KubeRay operator. Each pod, scraped on that
// port through forge's own collector translator (pkg/telemetry/collector,
// with the skill's allow list and sample limit) in the pinned
// otelcol-contrib, yields every metric the built-in Ray dashboard reads
// (obsbuiltin.RayMetrics, but the GPU ones), each in the otel_metrics_* table
// the dashboard reads it from.
//
// The cluster is named uniquely and deleted by that exact name. The collector
// scrapes through kubectl port-forwards (as a host target), so it needs no
// in-cluster image; the pod discovery and cluster stamp of the node agent are
// pinned by pkg/telemetry/collector and pkg/deploy.
func TestE2ENightlyRayMetricsSkillScrapesALiveRay(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster and runs Ray")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireDockerDaemon(t)
	requireK3dImages(t)
	col := otelcoltest.Find(t)
	col.HostNetwork = true

	kuberay, _ := mldiscover.TestedChartFor(mldiscover.KindKubeRay)
	dir := t.TempDir()
	metricsDir := filepath.Join(dir, "metrics")
	if err := os.MkdirAll(metricsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	metrics := raySkillMetrics(t, metricsDir)
	rayT, opT := metrics.target("ray"), metrics.target("kuberay")

	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Minute)
	defer cancel()

	archive := rayE2EImageArchive(ctx, t, dir)

	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-ray-metrics", "frmet")
	name := fmt.Sprintf("frmet-%d", time.Now().UnixNano()%1_000_000_000)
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

	createCtx, cancelCreate := context.WithTimeout(ctx, 180*time.Second)
	defer cancelCreate()
	createArgs, createErr := k3dkmsg.AddArgs(append([]string{"cluster", "create", name,
		"--servers", "1", "--agents", "0", "--no-lb",
		"--wait", "--timeout", "150s",
		"--k3s-arg", "--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%@server:*",
		"--k3s-arg", "--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels("cli-k3d-ml-ray-metrics")...))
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
	kubectl := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "kubectl", append([]string{"--kubeconfig", kubeconfig, "--context", kctx}, args...)...).CombinedOutput()
		return string(out), err
	}
	runCluster(ctx, t, nil, "k3d", "image", "import", "-c", name, archive)

	// forge's tested KubeRay, with its tested values (metrics on).
	tmplDir := filepath.Join(dir, "template")
	if err := os.MkdirAll(tmplDir, 0o755); err != nil {
		t.Fatal(err)
	}
	values := raySkillTemplate(t, tmplDir).values(t, "kuberay")
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kuberay.Name, kuberay.Chart, "--repo", kuberay.Repo, "--version", kuberay.Version,
		"--kubeconfig", kubeconfig, "--kube-context", kctx, "--namespace", kuberay.Namespace, "--create-namespace", "-f", values)
	if out, err := kubectl("-n", kuberay.Namespace, "wait", "deployment/"+kuberay.Name, "--for=condition=Available", "--timeout=6m"); err != nil {
		logs, _ := kubectl("-n", kuberay.Namespace, "logs", "deployment/"+kuberay.Name, "--tail=40")
		t.Fatalf("KubeRay %s never became Available: %v\n%s\n%s", kuberay.Version, err, out, logs)
	}

	// A RayCluster in the namespace the skill's Ray telemetry names, with a
	// worker group whose name has a dash (the dashboard joins a worker to its
	// head by session, not by parsing the pod name), and a RayJob beside it.
	ns := rayT.Namespaces[0]
	if out, err := kubectl("create", "namespace", ns); err != nil {
		t.Fatalf("create namespace %s: %v\n%s", ns, err, out)
	}
	//
	// Each node requests half its CPU limit. Ray sizes itself by the limit
	// (KubeRay's num-cpus) and the scheduler goes by the request: requested in
	// full, both clusters and the RayJob's submitter need 4.8 CPUs with the
	// add-ons, and the nightly runner has 4, so the RayJob's head never started.
	node := func(container, request, limit, mem string) map[string]any {
		return map[string]any{"spec": map[string]any{"containers": []any{map[string]any{
			"name": container, "image": rayE2EImage, "resources": map[string]any{
				"requests": map[string]any{"cpu": request, "memory": mem},
				"limits":   map[string]any{"cpu": limit, "memory": mem}}}}}}
	}
	objects := filepath.Join(dir, "ray.json")
	writeRayJSON(t, objects, map[string]any{"apiVersion": "v1", "kind": "List", "items": []any{
		map[string]any{"apiVersion": "ray.io/v1", "kind": "RayCluster", "metadata": map[string]any{"name": "metrics"},
			"spec": map[string]any{"rayVersion": "2.52.0",
				"headGroupSpec": map[string]any{"rayStartParams": map[string]any{}, "template": node("ray-head", "1", "2", "3Gi")},
				"workerGroupSpecs": []any{map[string]any{"groupName": "cpu-group", "replicas": 1, "minReplicas": 1, "maxReplicas": 1,
					"rayStartParams": map[string]any{}, "template": node("ray-worker", "500m", "1", "2Gi")}}}},
		map[string]any{"apiVersion": "ray.io/v1", "kind": "RayJob", "metadata": map[string]any{"name": "one-shot"},
			"spec": map[string]any{"entrypoint": "python -c 'import ray; ray.init(); print(ray.cluster_resources())'",
				"shutdownAfterJobFinishes": true,
				"rayClusterSpec": map[string]any{"rayVersion": "2.52.0",
					"headGroupSpec": map[string]any{"rayStartParams": map[string]any{}, "template": node("ray-head", "500m", "1", "2Gi")}}}},
	}})
	if out, err := kubectl("-n", ns, "apply", "-f", objects); err != nil {
		t.Fatalf("apply the RayCluster and RayJob: %v\n%s", err, out)
	}
	for i := 0; ; i++ {
		out, _ := kubectl("-n", ns, "get", "pods", "-l", "ray.io/cluster=metrics", "--no-headers")
		if strings.Count(out, "Running") >= 2 {
			break
		}
		if i > 120 {
			desc, _ := kubectl("-n", ns, "get", "rayclusters,pods", "-o", "wide")
			t.Fatalf("the RayCluster's head and worker never ran:\n%s", desc)
		}
		time.Sleep(5 * time.Second)
	}
	if out, err := kubectl("-n", ns, "wait", "pods", "-l", "ray.io/cluster=metrics", "--for=condition=Ready", "--timeout=8m"); err != nil {
		t.Fatalf("the RayCluster's pods are not Ready: %v\n%s", err, out)
	}

	// The skill's Ray selector selects exactly this cluster's head and worker
	// (the RayJob's own cluster may be up too, and is selected as well), and
	// every selected container declares the scraped port as `metrics`.
	selected := podsBy(t, kubectl, ns, rayT.Selector)
	var head, worker string
	for _, p := range selected {
		switch {
		case p.Labels["ray.io/cluster"] == "metrics" && p.Labels["ray.io/node-type"] == "head":
			head = p.Name
		case p.Labels["ray.io/cluster"] == "metrics" && p.Labels["ray.io/node-type"] == "worker":
			worker = p.Name
		}
		if !p.declaresPort(rayT.Metrics[0].Port, "metrics") {
			t.Errorf("Ray pod %s does not declare port %d as `metrics`: the skill's scrape port is wrong", p.Name, rayT.Metrics[0].Port)
		}
	}
	if head == "" || worker == "" {
		t.Fatalf("the skill's Ray selector %v did not select the cluster's head and worker: %+v", rayT.Selector, selected)
	}
	if !strings.HasPrefix(head, "metrics-head-") || !strings.HasPrefix(worker, "metrics-cpu-group-worker-") {
		t.Errorf("KubeRay's pod names changed (head %s, worker %s): the dashboard names a cluster by its head pod", head, worker)
	}
	ops := podsBy(t, kubectl, opT.Namespaces[0], opT.Selector)
	if len(ops) != 1 {
		t.Fatalf("the skill's operator selector %v selects %d pods, want the operator's one", opT.Selector, len(ops))
	}

	// Work for every panel: tasks, an actor, an object, a Serve app with
	// traffic and one 404.
	work := filepath.Join(dir, "work.py")
	if err := os.WriteFile(work, []byte(rayWorkload), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := kubectl("-n", ns, "cp", work, head+":/tmp/work.py", "-c", "ray-head"); err != nil {
		t.Fatalf("copy the workload to the head: %v\n%s", err, out)
	}
	if out, err := kubectl("-n", ns, "exec", head, "-c", "ray-head", "--", "python", "/tmp/work.py"); err != nil || !strings.Contains(out, "work done") {
		t.Fatalf("the workload did not run on the head: %v\n%s", err, out)
	}
	if out, err := kubectl("-n", ns, "wait", "rayjob/one-shot", "--for=jsonpath={.status.jobDeploymentStatus}=Complete", "--timeout=10m"); err != nil {
		st, _ := kubectl("-n", ns, "get", "rayjob/one-shot", "-o", "jsonpath={.status}")
		t.Fatalf("the RayJob did not complete: %v\n%s\nstatus: %s\nunschedulable:\n%s", err, out, st, rayUnschedulable(kubectl, ns))
	}

	// Scrape each pod on the skill's port through forge's collector
	// translator, with the skill's allow list and sample limit.
	var targets []telemetry.Target
	scrape := func(service, namespace, pod string, from telemetry.Target) {
		port := freePortE2E(t)
		pf := exec.CommandContext(ctx, "kubectl", "--kubeconfig", kubeconfig, "--context", kctx, "-n", namespace,
			"port-forward", "pod/"+pod, fmt.Sprintf("%d:%d", port, from.Metrics[0].Port))
		if err := pf.Start(); err != nil {
			t.Fatalf("port-forward %s: %v", pod, err)
		}
		t.Cleanup(func() { _ = pf.Process.Kill(); _ = pf.Wait() })
		m := from.Metrics[0]
		m.Port, m.Interval, m.Timeout = port, "10s", "5s"
		targets = append(targets, telemetry.Target{ServiceName: service, Scope: telemetry.ScopePlatform, Source: "observability:" + service,
			Attachment: telemetry.AttachObservability, Runtime: telemetry.RuntimeHost, Address: "127.0.0.1",
			Metrics: []telemetry.MetricsScrape{m}})
	}
	scrape("ray-head", ns, head, rayT)
	scrape("ray-worker", ns, worker, rayT)
	scrape("kuberay", opT.Namespaces[0], ops[0].Name, opT)
	for _, tg := range targets { // each port-forward listens before the collector starts
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(tg.Metrics[0].Port))
		testkit.Eventually(t, "the port-forward to "+tg.ServiceName+" listens on "+addr, func() bool {
			c, err := net.DialTimeout("tcp", addr, time.Second)
			if err == nil {
				_ = c.Close()
			}
			return err == nil
		}, testkit.Within(30*time.Second))
	}

	out := filepath.Join(dir, "metrics.json")
	got := runRayCollector(ctx, t, col, dir, targets, out)

	var missing []string
	for _, m := range obsbuiltin.RayMetrics() {
		if m.When == "gpu" {
			continue // a CPU cluster exports no GPU series
		}
		table, ok := got[m.Name]
		switch {
		case !ok:
			missing = append(missing, m.Name)
		case table != m.Table:
			t.Errorf("%s lands in otel_metrics_%s; the dashboard reads it from otel_metrics_%s", m.Name, table, m.Table)
		}
	}
	if len(missing) > 0 {
		t.Errorf("the live Ray and KubeRay scrape lacks metrics the Ray dashboard reads: %v\n(got %d names)", missing, len(got))
	}
}

// rayWorkload gives a Ray cluster tasks, an actor, an object in the store and
// a Ray Serve app with traffic, then waits a few export intervals so every
// series is on the nodes' metrics endpoints.
const rayWorkload = `import time, urllib.request, urllib.error
import ray
from ray import serve
ray.init()

@ray.remote(num_cpus=0.1)
def f(x):
    time.sleep(0.1)
    return x * 2

@ray.remote(num_cpus=0.1)
class Counter:
    def __init__(self):
        self.n = 0
    def inc(self):
        self.n += 1
        return self.n

print(sum(ray.get([f.remote(i) for i in range(20)])))
c = Counter.remote()
[ray.get(c.inc.remote()) for _ in range(5)]
big = ray.put(b"x" * 20_000_000)

@serve.deployment(ray_actor_options={"num_cpus": 0.1})
class Hello:
    def __call__(self, req):
        return "hi"

serve.run(Hello.bind(), name="hello", route_prefix="/hello")
for _ in range(30):
    urllib.request.urlopen("http://127.0.0.1:8000/hello").read()
try:
    urllib.request.urlopen("http://127.0.0.1:8000/nope")
except urllib.error.HTTPError:
    pass
time.sleep(30)
print("work done")
`

// runRayCollector runs the pinned collector over targets (rendered by forge's
// translator, with a file exporter) until every name the Ray dashboard reads
// has arrived or two minutes pass, and returns each metric name with the
// otel_metrics_* table it lands in ("gauge", "sum", "histogram").
func runRayCollector(ctx context.Context, t *testing.T, col otelcoltest.Collector, dir string, targets []telemetry.Target, out string) map[string]string {
	t.Helper()
	frag, err := collector.Build(targets, collector.Options{Runtime: telemetry.RuntimeHost, MetricsExporters: []string{"file"}})
	if err != nil {
		t.Fatalf("forge's collector translator refused the skill's scrape: %v", err)
	}
	cfg := map[string]any{"exporters": map[string]any{"file": map[string]any{"path": out, "flush_interval": "1s"}}}
	if err := frag.MergeInto(cfg); err != nil {
		t.Fatal(err)
	}
	b, err := yaml.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "otelcol.yaml")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("forge-ray-metrics-%d", time.Now().UnixNano())
	cmd := otelcoltest.Command(ctx, col, dir, name, nil, "--config="+path)
	logs := filepath.Join(dir, "otelcol.log")
	lf, err := os.Create(logs)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdout, cmd.Stderr = lf, lf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the collector: %v", err)
	}
	stop := func() {
		if col.Binary == "" {
			_ = exec.Command("docker", "rm", "-f", name).Run()
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = lf.Close()
	}
	defer stop()

	want := map[string]bool{}
	for _, m := range obsbuiltin.RayMetrics() {
		if m.When != "gpu" {
			want[m.Name] = true
		}
	}
	var got map[string]string
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		time.Sleep(5 * time.Second)
		got = readMetricTables(t, out)
		complete := true
		for n := range want {
			complete = complete && got[n] != ""
		}
		if complete {
			return got
		}
	}
	text, _ := os.ReadFile(logs)
	t.Logf("collector config:\n%s\ncollector log (tail):\n%s", b, tail(string(text), 40))
	return got
}

// readMetricTables reads the file exporter's OTLP JSON lines: each metric's
// name and the otel_metrics_* table its data type lands in.
func readMetricTables(t *testing.T, path string) map[string]string {
	t.Helper()
	got := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return got
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 64<<20)
	for sc.Scan() {
		var doc struct {
			ResourceMetrics []struct {
				ScopeMetrics []struct {
					Metrics []map[string]json.RawMessage `json:"metrics"`
				} `json:"scopeMetrics"`
			} `json:"resourceMetrics"`
		}
		if json.Unmarshal(sc.Bytes(), &doc) != nil {
			continue // a line being written
		}
		for _, rm := range doc.ResourceMetrics {
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					var name string
					_ = json.Unmarshal(m["name"], &name)
					for _, table := range []string{"gauge", "sum", "histogram", "summary", "exponentialHistogram"} {
						if _, ok := m[table]; ok {
							got[name] = table
						}
					}
				}
			}
		}
	}
	return got
}

func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// rayPod is a pod as the selector checks read it.
type rayPod struct {
	Name   string
	Labels map[string]string
	Ports  []struct {
		Name          string `json:"name"`
		ContainerPort int    `json:"containerPort"`
	}
}

func (p rayPod) declaresPort(port int, name string) bool {
	for _, cp := range p.Ports {
		if cp.ContainerPort == port && cp.Name == name {
			return true
		}
	}
	return false
}

// podsBy lists the pods of namespace the selector selects, as the scrape's
// pod discovery does (an equality selector).
func podsBy(t *testing.T, kubectl func(...string) (string, error), namespace string, selector map[string]string) []rayPod {
	t.Helper()
	var sel []string
	for k, v := range selector {
		sel = append(sel, k+"="+v)
	}
	out, err := kubectl("-n", namespace, "get", "pods", "-l", strings.Join(sel, ","), "-o", "json")
	if err != nil {
		t.Fatalf("list pods by %v: %v\n%s", selector, err, out)
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name   string            `json:"name"`
				Labels map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Containers []struct {
					Ports []struct {
						Name          string `json:"name"`
						ContainerPort int    `json:"containerPort"`
					} `json:"ports"`
				} `json:"containers"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	var pods []rayPod
	for _, it := range list.Items {
		p := rayPod{Name: it.Metadata.Name, Labels: it.Metadata.Labels}
		for _, c := range it.Spec.Containers {
			p.Ports = append(p.Ports, c.Ports...)
		}
		pods = append(pods, p)
	}
	return pods
}

// raySkillMetricsDoc is the deploy/ray skill's "Metrics" block, evaluated.
type raySkillMetricsDoc struct {
	Telemetry []telemetry.Target `json:"telemetry"`
}

func (d raySkillMetricsDoc) target(service string) telemetry.Target {
	for _, t := range d.Telemetry {
		if t.ServiceName == service {
			return t
		}
	}
	return telemetry.Target{}
}

// raySkillMetrics evaluates the first python block under "## Metrics" of the
// deploy/ray skill, as printed, with forge's KCL module, and reads each
// declared Telemetry's service, namespaces, selector and scrape.
func raySkillMetrics(t *testing.T, dir string) raySkillMetricsDoc {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "templates", "project", "skills", "forge", "deploy", "ray", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "\n## Metrics\n")
	if i < 0 {
		t.Fatal("the deploy/ray skill has no \"## Metrics\" section")
	}
	start := strings.Index(src[i:], "```python\n")
	if start < 0 {
		t.Fatal("the deploy/ray skill's Metrics section has no python block")
	}
	body := src[i+start+len("```python\n"):]
	block := body[:strings.Index(body, "\n```")]
	k := filepath.Join(dir, "metrics.k")
	if err := os.WriteFile(k, []byte("import forge\n\n"+block+`
telemetry = [{
    service_name = t.service_name, namespaces = t.namespaces, selector = t.selector
    metrics = [{port = m.port, allow = m.allow, sample_limit = m.sample_limit} for m in t.metrics]
} for t in _telemetry]
`), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := kclrender.Run(dir, k, nil)
	if err != nil {
		t.Fatalf("evaluate the deploy/ray skill's Metrics block: %v", err)
	}
	var doc raySkillMetricsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("the deploy/ray Metrics block did not evaluate to telemetry (%v):\n%s", err, raw)
	}
	for _, svc := range []string{"ray", "kuberay"} {
		tg := doc.target(svc)
		if len(tg.Namespaces) == 0 || len(tg.Selector) == 0 || len(tg.Metrics) == 0 {
			t.Fatalf("the deploy/ray Metrics block declares no complete %q telemetry:\n%s", svc, raw)
		}
	}
	return doc
}
