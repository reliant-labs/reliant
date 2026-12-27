//go:build e2e

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/mldiscover"
	"github.com/reliant-labs/forge/internal/testdocker"
)

// TestE2ENightlyRayServeSkillTemplateServesAnAnswer evaluates the deploy/ray/serving
// skill's template exactly as the skill prints it, installs forge's tested
// KubeRay chart (with deploy/ray's values) on a REAL k3d cluster, applies the
// template's ConfigMap and RayService, and proves on CPU what the skill says:
//
//   - the RayService becomes Ready and its serve Service answers;
//
//   - the head (found by the template's telemetry selector) exports the Ray
//     Serve metrics the skill names on the telemetry's port;
//
//   - a serveConfigV2-only change is applied in place, and a cluster change
//     brings up a pending cluster that becomes active while the service
//     keeps answering;
//
//   - with Kueue's ray.io/rayservice integration on, an unqueued RayService
//     is left alone, a queued one is refused unless upgradeStrategy is None,
//     and a queued None one is admitted (one Workload) and serves.
//
//     FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 45m -run TestE2ENightlyRayServeSkillTemplate ./internal/cli/
//
// The cluster is named uniquely and deleted by that exact name.
func TestE2ENightlyRayServeSkillTemplateServesAnAnswer(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster and runs Ray Serve")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireDockerDaemon(t)
	requireK3dImages(t)

	kuberay, _ := mldiscover.TestedChartFor(mldiscover.KindKubeRay)
	kueue, _ := mldiscover.TestedChartFor(mldiscover.KindKueue)
	dir := t.TempDir()
	rayDir := filepath.Join(dir, "ray")
	if err := os.MkdirAll(rayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ray := raySkillTemplate(t, rayDir) // deploy/ray: the charts' values and the queues
	tmpl := rayServeSkillTemplate(t, dir)
	svc := tmpl.rayService(t)
	name := svc["metadata"].(map[string]any)["name"].(string)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()

	rayImage := rayE2EImageArchive(ctx, t, dir)

	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-rayservice", "fserve")
	cluster := fmt.Sprintf("fserve-%d", time.Now().UnixNano()%1_000_000_000)
	kubeconfig := filepath.Join(dir, "kubeconfig")
	kctx := "k3d-" + cluster
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = withKubeconfigLock(func() error {
			out, err := exec.CommandContext(cleanup, "k3d", "cluster", "delete", cluster).CombinedOutput()
			t.Logf("cleanup: k3d cluster delete %s: err=%v\n%s", cluster, err, out)
			return err
		})
		for attempt := 0; attempt < 4; attempt++ {
			ids, _ := exec.CommandContext(cleanup, "docker", "ps", "-aq", "--filter", "label=k3d.cluster="+cluster).Output()
			left := strings.Fields(string(ids))
			if len(left) == 0 {
				break
			}
			_ = exec.CommandContext(cleanup, "docker", append([]string{"rm", "-fv"}, left...)...).Run()
			time.Sleep(5 * time.Second)
		}
		_ = exec.CommandContext(cleanup, "docker", "volume", "rm", "k3d-"+cluster+"-images").Run()
		_ = exec.CommandContext(cleanup, "docker", "network", "rm", "k3d-"+cluster).Run()
	})

	createCtx, cancelCreate := context.WithTimeout(ctx, 180*time.Second)
	defer cancelCreate()
	createArgs, createErr := k3dkmsg.AddArgs(append([]string{"cluster", "create", cluster,
		"--servers", "1", "--agents", "0", "--no-lb",
		"--wait", "--timeout", "150s",
		"--k3s-arg", "--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%@server:*",
		"--k3s-arg", "--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels("cli-k3d-ml-rayservice")...))
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "k3d", createArgs...).Run()
	}
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "k3d", "kubeconfig", "write", cluster,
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
	runCluster(ctx, t, nil, "k3d", "image", "import", "-c", cluster, rayImage)

	available := func(ns, deploy, what string) {
		t.Helper()
		if out, err := kubectl("-n", ns, "wait", deploy, "--for=condition=Available", "--timeout=6m"); err != nil {
			pods, _ := kubectl("-n", ns, "get", "pods", "-o", "wide")
			logs, _ := kubectl("-n", ns, "logs", deploy, "--all-containers", "--tail=40")
			t.Fatalf("%s with the tested values never became Available: %v\n%s\npods:\n%s\nlogs:\n%s", what, err, out, pods, logs)
		}
	}
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kuberay.Name, kuberay.Chart, "--repo", kuberay.Repo, "--version", kuberay.Version,
		"--kube-context", kctx, "--namespace", kuberay.Namespace, "--create-namespace", "-f", ray.values(t, "kuberay"))
	available(kuberay.Namespace, "deployment/"+kuberay.Name, "KubeRay "+kuberay.Version)

	if out, err := kubectl("create", "namespace", "ml"); err != nil {
		t.Fatalf("create namespace ml: %v\n%s", err, out)
	}
	objects := filepath.Join(dir, "objects.json")
	writeRayJSON(t, objects, map[string]any{"apiVersion": "v1", "kind": "List", "items": tmpl.Objects})
	if out, err := kubectl("-n", "ml", "apply", "-f", objects); err != nil {
		t.Fatalf("apply the template's objects: %v\n%s", err, out)
	}

	describe := func() string {
		get, _ := kubectl("-n", "ml", "get", "rayservices,rayclusters,pods,svc,workloads", "-o", "wide")
		st, _ := kubectl("-n", "ml", "get", "rayservices", "-o", "jsonpath={range .items[*]}{.metadata.name}: {.status}{\"\\n\"}{end}")
		return get + "\n" + st
	}
	ready := func(rs string) {
		t.Helper()
		if out, err := kubectl("-n", "ml", "wait", "rayservice/"+rs, "--for=condition=Ready", "--timeout=12m"); err != nil {
			t.Fatalf("RayService %s never became Ready: %v\n%s\n%s", rs, err, out, describe())
		}
	}
	ready(name)

	// The serve Service, as the skill names it, answers.
	serveSvc := name + "-serve-svc"
	ask := func(query string) (string, error) {
		return kubectl("get", "--raw", "/api/v1/namespaces/ml/services/"+serveSvc+":serve/proxy/"+query)
	}
	var answer struct{ N, Answer int }
	got, err := ask("?n=6")
	if err != nil || json.Unmarshal([]byte(strings.TrimSpace(got)), &answer) != nil || answer.N != 6 || answer.Answer != 42 {
		t.Fatalf("GET %s/?n=6 = %q (err=%v), want {\"n\": 6, \"answer\": 42}\n%s", serveSvc, got, err, describe())
	}
	t.Logf("GET %s/?n=6 -> %s", serveSvc, strings.TrimSpace(got))
	if _, err := ask("?n=not-a-number"); err == nil {
		t.Errorf("GET %s/?n=not-a-number succeeded; the app should fail it (an error request for the metrics)", serveSvc)
	}
	for i := 0; i < 5; i++ {
		_, _ = ask(fmt.Sprintf("?n=%d", i))
	}

	st := rayServiceStatus(t, kubectl, name)
	active := st.Active.RayClusterName
	if active == "" || st.Pending.RayClusterName != "" || st.NumServeEndpoints < 1 || st.Active.Applications["answer"].Status != "RUNNING" {
		t.Errorf("a Ready RayService's status: active %q, pending %q, numServeEndpoints %d, applications %+v",
			active, st.Pending.RayClusterName, st.NumServeEndpoints, st.Active.Applications)
	}
	t.Logf("Ready RayService status (the inventory's fields):\n%s", st.raw)

	// The head, by the template's telemetry selector, exports the Serve
	// metrics on the telemetry's port.
	head := podBySelector(t, kubectl, tmpl.TelemetrySelector)
	if !strings.HasPrefix(head, active+"-head") {
		t.Errorf("the telemetry selector matched pod %s, not the active cluster %s's head", head, active)
	}
	allow := regexp.MustCompile("^(?:" + tmpl.TelemetryAllow + ")$")
	want := []string{
		"ray_serve_num_http_requests_total", "ray_serve_http_request_latency_ms_bucket",
		"ray_serve_num_http_error_requests_total", "ray_serve_num_ongoing_http_requests",
		"ray_serve_deployment_replica_healthy",
	}
	var families map[string][]string
	deadline := time.Now().Add(4 * time.Minute)
	for {
		families = serveMetricFamilies(t, kubectl, head, tmpl.TelemetryPort, allow)
		missing := slices.DeleteFunc(slices.Clone(want), func(w string) bool { _, ok := families[w]; return ok })
		if len(missing) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the head %s's :%d/metrics lacks %v after 4m; it has:\n%s", head, tmpl.TelemetryPort, missing, formatFamilies(families))
		}
		_, _ = ask("?n=1")
		time.Sleep(10 * time.Second)
	}
	t.Logf("Ray Serve metrics on %s:%d (name {label keys}):\n%s", head, tmpl.TelemetryPort, formatFamilies(families))
	for _, l := range []string{"route", "method", "application", "status_code"} {
		if !slices.Contains(families["ray_serve_num_http_requests_total"], l) {
			t.Errorf("ray_serve_num_http_requests_total has no %q label: %v", l, families["ray_serve_num_http_requests_total"])
		}
	}
	for _, l := range []string{"deployment", "replica", "application"} {
		if !slices.Contains(families["ray_serve_deployment_replica_healthy"], l) {
			t.Errorf("ray_serve_deployment_replica_healthy has no %q label: %v", l, families["ray_serve_deployment_replica_healthy"])
		}
	}

	// A serveConfigV2-only change is applied to the active cluster.
	cfg := `{"applications":[{"name":"answer","import_path":"answer:app","route_prefix":"/","deployments":[{"name":"Answer","num_replicas":2}]}]}`
	patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"serveConfigV2": cfg}})
	if out, err := kubectl("-n", "ml", "patch", "rayservice/"+name, "--type=merge", "-p", string(patch)); err != nil {
		t.Fatalf("patch serveConfigV2: %v\n%s", err, out)
	}
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Second) {
		if s := rayServiceStatus(t, kubectl, name); s.Pending.RayClusterName != "" || s.Active.RayClusterName != active {
			t.Fatalf("a serveConfigV2-only change made a new cluster (pending %q, active %q, was %q)", s.Pending.RayClusterName, s.Active.RayClusterName, active)
		}
	}
	if got, err := ask("?n=2"); err != nil || !strings.Contains(got, `"answer":14`) && !strings.Contains(got, `"answer": 14`) {
		t.Errorf("after the serveConfigV2 change GET ?n=2 = %q (err=%v)", got, err)
	}

	// A cluster change: a pending cluster comes up, becomes active, and the
	// service answers throughout.
	ops := `[{"op":"replace","path":"/spec/rayClusterConfig/headGroupSpec/template/spec/containers/0/env/1/value","value":"service.version=e2e-upgrade"}]`
	if out, err := kubectl("-n", "ml", "patch", "rayservice/"+name, "--type=json", "-p", ops); err != nil {
		t.Fatalf("patch the cluster spec: %v\n%s", err, out)
	}
	var pending, pendingRaw string
	answered, failed, answeredWhilePending := 0, 0, 0
	for end := time.Now().Add(12 * time.Minute); ; time.Sleep(3 * time.Second) {
		s := rayServiceStatus(t, kubectl, name)
		if s.Pending.RayClusterName != "" && pending == "" {
			pending = s.Pending.RayClusterName
		}
		if s.Pending.RayClusterName != "" {
			pendingRaw = s.raw
		}
		_, err := ask("?n=3")
		switch {
		case err != nil:
			failed++
		case s.Pending.RayClusterName != "":
			answered++
			answeredWhilePending++
		default:
			answered++
		}
		if pending != "" && s.Active.RayClusterName == pending && s.Pending.RayClusterName == "" && s.Ready {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the cluster change never completed (pending seen %q, now active %q pending %q)\n%s", pending, s.Active.RayClusterName, s.Pending.RayClusterName, describe())
		}
	}
	if pending == active {
		t.Errorf("the upgrade reused the active cluster %s", active)
	}
	if answeredWhilePending == 0 {
		t.Errorf("the service never answered while the pending cluster %s came up (%d failed)", pending, failed)
	}
	t.Logf("upgrade: active %s -> %s; %d answers (%d while pending), %d failed requests", active, pending, answered, answeredWhilePending, failed)
	t.Logf("RayService status during the upgrade:\n%s", pendingRaw)
	if got, err := ask("?n=6"); err != nil || !strings.Contains(got, "42") {
		t.Errorf("after the upgrade GET ?n=6 = %q (err=%v)", got, err)
	}
	owned, _ := kubectl("-n", "ml", "get", "raycluster/"+pending, "-o", "jsonpath={.metadata.ownerReferences[0].kind}/{.metadata.ownerReferences[0].name} {.metadata.labels}")
	t.Logf("the new active cluster: %s", owned)
	if !strings.HasPrefix(owned, "RayService/"+name) {
		t.Errorf("the active RayCluster %s is not owned by RayService %s: %s", pending, name, owned)
	}

	// Kueue, with its RayService integration on (forge's tested values
	// leave it out).
	kv := ray.KueueValues
	ints := kv["managerConfig"].(map[string]any)["structuredOverrides"].(map[string]any)["integrations"].(map[string]any)
	if slices.Contains(toStrings(ints["frameworks"]), "ray.io/rayservice") {
		t.Errorf("forge's tested Kueue values already enable ray.io/rayservice; the skill says they leave it out")
	}
	ints["frameworks"] = append(ints["frameworks"].([]any), "ray.io/rayservice")
	kueueValues := filepath.Join(dir, "kueue-rayservice-values.json")
	writeRayJSON(t, kueueValues, kv)
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kueue.Name, kueue.OCI, "--version", kueue.Version,
		"--kube-context", kctx, "--namespace", kueue.Namespace, "--create-namespace", "-f", kueueValues)
	available(kueue.Namespace, "deployment/"+kueue.Name+"-controller-manager", "Kueue "+kueue.Version)
	if out, err := kubectl("-n", kueue.Namespace, "wait", "pods", "--all", "--for=condition=Ready", "--timeout=3m"); err != nil {
		t.Fatalf("Kueue's pods are not Ready: %v\n%s", err, out)
	}
	var queues []map[string]any
	for _, o := range ray.Objects {
		if k := o["kind"]; k == "ResourceFlavor" || k == "ClusterQueue" || k == "LocalQueue" {
			queues = append(queues, o)
		}
	}
	queuesFile := filepath.Join(dir, "queues.json")
	writeRayJSON(t, queuesFile, map[string]any{"apiVersion": "v1", "kind": "List", "items": queues})
	var out string
	for attempt := 0; attempt < 12; attempt++ { // the webhook may still warm up
		if out, err = kubectl("-n", "ml", "apply", "-f", queuesFile); err == nil {
			break
		}
		time.Sleep(5 * time.Second)
	}
	if err != nil {
		t.Fatalf("apply deploy/ray's queues: %v\n%s", err, out)
	}

	queued := tmpl.rayService(t)
	meta := queued["metadata"].(map[string]any)
	meta["name"] = "answer-queued"
	labels, _ := meta["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	labels["kueue.x-k8s.io/queue-name"] = "team-ray"
	meta["labels"] = labels
	queuedFile := filepath.Join(dir, "queued.json")
	writeRayJSON(t, queuedFile, queued)
	if out, err := kubectl("-n", "ml", "apply", "--dry-run=server", "-f", queuedFile); err == nil || !strings.Contains(out, "zero-downtime upgrades require") {
		t.Errorf("Kueue admitted a queued RayService with upgradeStrategy NewCluster (err=%v):\n%s", err, out)
	} else {
		t.Logf("Kueue refuses a queued NewCluster RayService: %s", strings.TrimSpace(out))
	}
	queued["spec"].(map[string]any)["upgradeStrategy"] = map[string]any{"type": "None"}
	writeRayJSON(t, queuedFile, queued)
	if out, err := kubectl("-n", "ml", "apply", "-f", queuedFile); err != nil {
		t.Fatalf("apply a queued RayService with upgradeStrategy None: %v\n%s", err, out)
	}
	ready("answer-queued")
	wl, err := kubectl("-n", "ml", "get", "workloads", "-o", "json")
	if err != nil {
		t.Fatalf("list workloads: %v\n%s", err, wl)
	}
	var wls struct {
		Items []struct {
			Metadata struct {
				OwnerReferences []struct{ Kind, Name string } `json:"ownerReferences"`
			} `json:"metadata"`
			Spec struct {
				PodSets []struct{ Name string } `json:"podSets"`
			} `json:"spec"`
			Status struct {
				Conditions []struct{ Type, Status string } `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(wl), &wls); err != nil {
		t.Fatal(err)
	}
	byOwner := map[string]int{}
	admitted := false
	var podSets []string
	for _, w := range wls.Items {
		for _, o := range w.Metadata.OwnerReferences {
			byOwner[o.Kind+"/"+o.Name]++
			if o.Kind == "RayService" && o.Name == "answer-queued" {
				for _, c := range w.Status.Conditions {
					admitted = admitted || (c.Type == "Admitted" && c.Status == "True")
				}
				for _, p := range w.Spec.PodSets {
					podSets = append(podSets, p.Name)
				}
			}
		}
	}
	if byOwner["RayService/answer-queued"] != 1 || !admitted {
		t.Errorf("want one admitted Workload owned by the queued RayService; by owner %v, admitted %v:\n%s", byOwner, admitted, wl)
	}
	if n := byOwner["RayService/"+name]; n != 0 {
		t.Errorf("Kueue made %d Workload(s) for the unqueued RayService %s", n, name)
	}
	t.Logf("Kueue: Workloads by owner %v; the queued RayService's pod sets %v", byOwner, podSets)
	queuedSvc := "/api/v1/namespaces/ml/services/answer-queued-serve-svc:serve/proxy/?n=5"
	if got, err := kubectl("get", "--raw", queuedSvc); err != nil || !strings.Contains(got, "35") {
		t.Errorf("the queued RayService's GET ?n=5 = %q (err=%v)", got, err)
	}
}

// rayServe is the deploy/ray/serving skill's template, evaluated.
type rayServe struct {
	Objects           []map[string]any  `json:"objects"`
	TelemetrySelector map[string]string `json:"telemetry_selector"`
	TelemetryPort     int               `json:"telemetry_port"`
	TelemetryAllow    string            `json:"telemetry_allow"`
}

// rayServeSkillTemplate evaluates the first python block under "## The
// template" of the deploy/ray/serving skill, as printed, with forge's KCL
// module.
func rayServeSkillTemplate(t *testing.T, dir string) rayServe {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "templates", "project", "skills", "forge", "deploy", "ray", "serving", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "## The template")
	if i < 0 {
		t.Fatal("the deploy/ray/serving skill has no \"## The template\" section")
	}
	start := strings.Index(src[i:], "```python\n")
	end := strings.Index(src[i+start+len("```python\n"):], "\n```")
	if start < 0 || end < 0 {
		t.Fatal("the deploy/ray/serving skill's template has no python block")
	}
	block := src[i+start+len("```python\n") : i+start+len("```python\n")+end]
	k := filepath.Join(dir, "serving.k")
	if err := os.WriteFile(k, []byte(block+`
objects = [o for m in _manifests for o in m.objects]
telemetry_selector = _manifests[0].telemetry[0].selector
telemetry_port = _manifests[0].telemetry[0].metrics[0].port
telemetry_allow = _manifests[0].telemetry[0].metrics[0].allow
`), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := kclrender.Run(dir, k, nil)
	if err != nil {
		t.Fatalf("evaluate the deploy/ray/serving skill's template: %v", err)
	}
	var out rayServe
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Objects) == 0 || len(out.TelemetrySelector) == 0 || out.TelemetryPort == 0 {
		t.Fatalf("the deploy/ray/serving template did not evaluate to objects and a telemetry scrape (%v):\n%s", err, raw)
	}
	return out
}

// rayService is a deep copy of the template's RayService.
func (s rayServe) rayService(t *testing.T) map[string]any {
	t.Helper()
	for _, o := range s.Objects {
		if o["kind"] == "RayService" {
			b, _ := json.Marshal(o)
			var c map[string]any
			_ = json.Unmarshal(b, &c)
			return c
		}
	}
	t.Fatal("the deploy/ray/serving template declares no RayService")
	return nil
}

// rayServiceState is the part of a RayService's status the inventory ships.
type rayServiceState struct {
	NumServeEndpoints int
	Active, Pending   struct {
		RayClusterName string                             `json:"rayClusterName"`
		Applications   map[string]struct{ Status string } `json:"applicationStatuses"`
	}
	Ready bool
	raw   string
}

func rayServiceStatus(t *testing.T, kubectl func(...string) (string, error), name string) rayServiceState {
	t.Helper()
	out, err := kubectl("-n", "ml", "get", "rayservice/"+name, "-o", "jsonpath={.status}")
	if err != nil {
		t.Fatalf("get rayservice %s: %v\n%s", name, err, out)
	}
	var st struct {
		NumServeEndpoints int                             `json:"numServeEndpoints"`
		Active            json.RawMessage                 `json:"activeServiceStatus"`
		Pending           json.RawMessage                 `json:"pendingServiceStatus"`
		Conditions        []struct{ Type, Status string } `json:"conditions"`
	}
	_ = json.Unmarshal([]byte(out), &st)
	s := rayServiceState{NumServeEndpoints: st.NumServeEndpoints, raw: out}
	if len(st.Active) > 0 {
		_ = json.Unmarshal(st.Active, &s.Active)
	}
	if len(st.Pending) > 0 {
		_ = json.Unmarshal(st.Pending, &s.Pending)
	}
	for _, c := range st.Conditions {
		s.Ready = s.Ready || (c.Type == "Ready" && c.Status == "True")
	}
	return s
}

// podBySelector is the one running pod in ml matching sel.
func podBySelector(t *testing.T, kubectl func(...string) (string, error), sel map[string]string) string {
	t.Helper()
	var parts []string
	for k, v := range sel {
		parts = append(parts, k+"="+v)
	}
	sort.Strings(parts)
	out, err := kubectl("-n", "ml", "get", "pods", "-l", strings.Join(parts, ","), "--field-selector=status.phase=Running", "-o", "jsonpath={.items[*].metadata.name}")
	if err != nil || len(strings.Fields(out)) != 1 {
		t.Fatalf("pods matching the telemetry selector %v: %q (err=%v), want exactly one", parts, out, err)
	}
	return strings.TrimSpace(out)
}

// serveMetricFamilies scrapes pod:port/metrics through the API server and
// returns each metric name allow matches with the label keys it carries.
func serveMetricFamilies(t *testing.T, kubectl func(...string) (string, error), pod string, port int, allow *regexp.Regexp) map[string][]string {
	t.Helper()
	out, err := kubectl("get", "--raw", fmt.Sprintf("/api/v1/namespaces/ml/pods/%s:%d/proxy/metrics", pod, port))
	if err != nil {
		t.Logf("scrape %s:%d: %v\n%.400s", pod, port, err, out)
		return nil
	}
	fams := map[string][]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		name, rest, _ := strings.Cut(line, "{")
		name = strings.Fields(name)[0]
		if !allow.MatchString(name) {
			continue
		}
		keys := fams[name]
		if body, _, ok := strings.Cut(rest, "}"); ok {
			for _, kv := range regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)="`).FindAllStringSubmatch(body, -1) {
				if !slices.Contains(keys, kv[1]) {
					keys = append(keys, kv[1])
				}
			}
		}
		sort.Strings(keys)
		fams[name] = keys
	}
	return fams
}

func formatFamilies(f map[string][]string) string {
	names := make([]string, 0, len(f))
	for n := range f {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "  %s {%s}\n", n, strings.Join(f[n], ", "))
	}
	return b.String()
}
