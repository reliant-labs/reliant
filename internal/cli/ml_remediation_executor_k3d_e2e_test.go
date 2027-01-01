//go:build e2e

package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/k3dkmsg"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/mlremediator"
	"github.com/reliant-labs/forge/internal/testdocker"
	"github.com/reliant-labs/forge/pkg/mlremediate"
)

// mlrStubCP is a control plane on the host, reached from the cluster as
// host.k3d.internal: it exchanges any ServiceAccount token naming the org
// org-e2e, answers pulls with Work (approvals, a halt) the test sets, and
// records reports. It also holds a stub training-run ledger (slice 7): the
// run's published checkpoints, the rewinds the executor records, and the
// fence they raise, which a publish (MlTrainingLedgerService/
// PublishMlCheckpoint) of a fenced attempt is refused by.
type mlrStubCP struct {
	URL string

	mu          sync.Mutex
	exchanges   int
	pulls       int
	work        mlremediator.Work
	reports     []mlremediator.Report
	checkpoints []mlremediator.LedgerCheckpoint
	rewinds     []mlremediator.RewindRequest
	fencedBelow int
	srv         *http.Server
}

func startMLRStubCP(t *testing.T) *mlrStubCP {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &mlrStubCP{URL: fmt.Sprintf("http://host.k3d.internal:%d", ln.Addr().(*net.TCPAddr).Port)}
	mux := http.NewServeMux()
	mux.HandleFunc("/controlplane.v1.AccessTokenService/ExchangeFederatedToken", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Provider, IDToken, OrgID string }
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		s.exchanges++
		s.mu.Unlock()
		if req.Provider != mlremediator.ProviderClusterServiceAccount || req.IDToken == "" {
			http.Error(w, `{"code":"unauthenticated","message":"no token"}`, http.StatusUnauthorized)
			return
		}
		// control-plane#4871 binds the exchange to the org the executor
		// names (the rendered org_id).
		if req.OrgID != "org-e2e" {
			http.Error(w, `{"code":"invalid_argument","message":"org_id is required"}`, http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"token": "rlat_e2e", "expiresAt": time.Now().Add(15 * time.Minute), "orgId": "org-e2e"})
	})
	mux.HandleFunc("/controlplane.v1.MlRemediationService/PullMlRemediationWork", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		s.pulls++
		work := s.work
		s.mu.Unlock()
		time.Sleep(2 * time.Second) // a short long poll
		_ = json.NewEncoder(w).Encode(work)
	})
	mux.HandleFunc("/controlplane.v1.MlRemediationService/ReportMlRemediation", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rlat_e2e" {
			http.Error(w, `{"code":"unauthenticated"}`, http.StatusUnauthorized)
			return
		}
		var req struct{ Reports []mlremediator.Report }
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		s.reports = append(s.reports, req.Reports...)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"accepted": len(req.Reports)})
	})
	mux.HandleFunc("/controlplane.v1.MlRemediationService/ListMlRunCheckpoints", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		s.mu.Lock()
		cps := append([]mlremediator.LedgerCheckpoint{}, s.checkpoints...)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"checkpoints": cps})
	})
	mux.HandleFunc("/controlplane.v1.MlRemediationService/RewindMlRun", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer rlat_e2e" {
			http.Error(w, `{"code":"unauthenticated"}`, http.StatusUnauthorized)
			return
		}
		var req mlremediator.RewindRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		defer s.mu.Unlock()
		var cp mlremediator.LedgerCheckpoint
		for _, c := range s.checkpoints {
			if c.CheckpointID == req.CheckpointID {
				cp = c
			}
		}
		if cp.CheckpointID == "" || int64(cp.Step) >= int64(req.SpikeStep) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"failed_precondition","message":"checkpoint_not_resumable"}`))
			return
		}
		s.rewinds = append(s.rewinds, req)
		s.fencedBelow = max(s.fencedBelow, req.FromAttempt+1)
		_ = json.NewEncoder(w).Encode(mlremediator.Rewound{Attempt: req.FromAttempt + 1, RewoundToStep: cp.Step, Checkpoint: cp, FencedBelow: s.fencedBelow})
	})
	mux.HandleFunc("/controlplane.v1.MlTrainingLedgerService/PublishMlCheckpoint", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Step    mlremediator.Int64 `json:"step"`
			Attempt int                `json:"attempt"`
			URI     string             `json:"uri"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		s.mu.Lock()
		defer s.mu.Unlock()
		if req.Attempt < s.fencedBelow {
			w.Header().Set("X-Forge-Error-Reason", "attempt_fenced")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"code":"failed_precondition","message":"attempt_fenced"}`))
			return
		}
		s.checkpoints = append(s.checkpoints, mlremediator.LedgerCheckpoint{CheckpointID: strconv.Itoa(len(s.checkpoints) + 1),
			PhaseKey: "train", Step: req.Step, Attempt: req.Attempt, URI: req.URI, Fence: "ledger"})
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "CHECKPOINT_STATUS_DURABLE"})
	})
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	t.Cleanup(func() { _ = s.srv.Close() })
	return s
}

func (s *mlrStubCP) setWork(w mlremediator.Work) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.work = w
}

func (s *mlrStubCP) snapshot() (exchanges, pulls int, reports []mlremediator.Report) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exchanges, s.pulls, append([]mlremediator.Report(nil), s.reports...)
}

// mlrCluster is a k3d cluster of two fake-GPU nodes in one pool, JobSet
// v0.13.0, and a one-pod CPU JobSet `train` in namespace research.
type mlrCluster struct {
	ctx           context.Context
	name, kctx    string
	server, agent string
	nodes         []string
	kubeconfig    string
	kubectl       func(args ...string) string
	trainNode     func() string
	jobsetUID     string
	executorImage string
}

// mlrOwner labels every cluster newMLRCluster makes, whatever its prefix.
const mlrOwner = "cli-k3d-ml-remediation-executor"

// newMLRCluster creates the cluster and builds and imports the executor's
// image (scripts/build-ml-remediator-image.sh --load). The cluster is named
// uniquely and deleted by that exact name.
func newMLRCluster(t *testing.T, prefix string, agents int) *mlrCluster {
	t.Helper()
	if testing.Short() {
		t.Skip("creates a real k3d cluster")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker", "go")
	requireDockerDaemon(t)
	requireK3dImages(t)
	chart := requireFakeGPUOperatorChart(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	t.Cleanup(cancel)
	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, mlrOwner, prefix)
	c := &mlrCluster{ctx: ctx, name: fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()%1_000_000_000)}
	c.kctx = "k3d-" + c.name
	c.server, c.agent = "k3d-"+c.name+"-server-0", "k3d-"+c.name+"-agent-0"
	c.nodes = []string{c.server}
	for i := 0; i < agents; i++ {
		c.nodes = append(c.nodes, fmt.Sprintf("k3d-%s-agent-%d", c.name, i))
	}
	c.kubeconfig = filepath.Join(t.TempDir(), "kubeconfig")
	c.executorImage = "forge-ml-remediator:" + c.name

	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = withKubeconfigLock(func() error {
			out, err := exec.CommandContext(cleanup, "k3d", "cluster", "delete", c.name).CombinedOutput()
			t.Logf("cleanup: k3d cluster delete %s: err=%v\n%s", c.name, err, out)
			return err
		})
		for attempt := 0; attempt < 4; attempt++ {
			ids, _ := exec.CommandContext(cleanup, "docker", "ps", "-aq", "--filter", "label=k3d.cluster="+c.name).Output()
			left := strings.Fields(string(ids))
			if len(left) == 0 {
				break
			}
			_ = exec.CommandContext(cleanup, "docker", append([]string{"rm", "-fv"}, left...)...).Run()
			time.Sleep(5 * time.Second)
		}
		_ = exec.CommandContext(cleanup, "docker", "volume", "rm", "k3d-"+c.name+"-images").Run()
		_ = exec.CommandContext(cleanup, "docker", "network", "rm", "k3d-"+c.name).Run()
		_ = exec.CommandContext(cleanup, "docker", "rmi", c.executorImage).Run()
	})

	// The image first: it needs no cluster.
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(ctx, filepath.Join(root, "scripts", "build-ml-remediator-image.sh"), "--load", c.executorImage)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the executor image: %v\n%s", err, out)
	}

	createCtx, cancelCreate := context.WithTimeout(ctx, 180*time.Second)
	defer cancelCreate()
	createArgs, createErr := k3dkmsg.AddArgs(append([]string{"cluster", "create", c.name,
		"--servers", "1", "--agents", strconv.Itoa(agents), "--no-lb", "--image", jobsetK3sImage,
		"--wait", "--timeout", "150s",
		"--k3s-arg", "--kubelet-arg=eviction-hard=imagefs.available<1%,nodefs.available<1%@server:*;agent:*",
		"--k3s-arg", "--kubelet-arg=eviction-minimum-reclaim=imagefs.available=1%,nodefs.available=1%@server:*;agent:*",
		"--k3s-arg", "--disable=runtimes@server:*",
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels(mlrOwner)...))
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "k3d", createArgs...).Run()
	}
	if createErr == nil {
		createErr = exec.CommandContext(createCtx, "k3d", "kubeconfig", "write", c.name,
			"--output", c.kubeconfig, "--overwrite", "--kubeconfig-switch-context=false").Run()
	}
	if createErr != nil {
		if e2eToolsRequired() {
			t.Fatalf("a k3d cluster did not come up (%v)", createErr)
		}
		t.Skipf("skipped: a k3d cluster did not come up (%v); see internal/k3dkmsg", createErr)
	}
	t.Setenv("KUBECONFIG", c.kubeconfig)
	c.kubectl = func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "kubectl", append([]string{"--context", c.kctx}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("kubectl %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	runCluster(ctx, t, nil, "k3d", "image", "import", "-c", c.name, c.executorImage)

	for _, n := range c.nodes {
		c.kubectl("label", "node", n, "run.ai/simulated-gpu-node-pool=default")
	}
	c.kubectl("create", "namespace", "gpu-operator")
	c.kubectl("label", "namespace", "gpu-operator", "pod-security.kubernetes.io/enforce=privileged")
	c.kubectl("delete", "runtimeclass", "nvidia", "--ignore-not-found")
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", "gpu-operator", chart,
		"--kube-context", c.kctx, "--namespace", "gpu-operator", "--wait", "--timeout", "8m")
	for _, n := range c.nodes {
		mlWaitFor(ctx, t, 5*time.Minute, "nvidia.com/gpu capacity on "+n, func() (string, bool) {
			out, _ := exec.CommandContext(ctx, "kubectl", "--context", c.kctx, "get", "node", n,
				"-o", `jsonpath={.status.capacity.nvidia\.com/gpu}`).Output()
			v, err := strconv.Atoi(strings.TrimSpace(string(out)))
			return string(out), err == nil && v > 0
		})
	}

	c.kubectl("apply", "--server-side", "-f", jobsetManifests)
	c.kubectl("-n", "jobset-system", "rollout", "status", "deployment/jobset-controller-manager", "--timeout", "5m")
	c.kubectl("create", "namespace", "research")
	// One pod, so the whole run is on one node; restarts allowed, so a
	// replace (its pods deleted) restarts the gang with restart-attempt+1.
	js := `apiVersion: jobset.x-k8s.io/v1alpha2
kind: JobSet
metadata: {name: train, namespace: research}
spec:
  failurePolicy: {maxRestarts: 5}
  replicatedJobs:
  - name: workers
    replicas: 1
    template:
      spec:
        parallelism: 1
        completions: 1
        backoffLimit: 0
        template:
          spec:
            terminationGracePeriodSeconds: 1
            containers:
            - name: sleep
              image: busybox:1.36
              # A rewind's ConfigMap (slice 7), read at container start;
              # optional, so the run starts without one.
              envFrom: [{configMapRef: {name: forge-rewind-train, optional: true}}]
              command: ["sh", "-c", "echo FORGE_RESUME_FROM=$FORGE_RESUME_FROM FORGE_RESUME_ATTEMPT=$FORGE_RESUME_ATTEMPT FORGE_SKIP_DATA=$FORGE_SKIP_DATA; exec sleep 3600"]
`
	mlWaitFor(ctx, t, 2*time.Minute, "the JobSet applied", func() (string, bool) {
		cmd := exec.CommandContext(ctx, "kubectl", "--context", c.kctx, "apply", "-f", "-")
		cmd.Stdin = strings.NewReader(js)
		out, err := cmd.CombinedOutput()
		return string(out), err == nil
	})
	c.jobsetUID = strings.TrimSpace(c.kubectl("-n", "research", "get", "jobset", "train", "-o", "jsonpath={.metadata.uid}"))
	c.trainNode = func() string {
		out, _ := exec.CommandContext(ctx, "kubectl", "--context", c.kctx, "-n", "research", "get", "pods",
			"-l", "jobset.sigs.k8s.io/jobset-name=train", "--field-selector", "status.phase=Running",
			"-o", "jsonpath={.items[0].spec.nodeName}").Output()
		return strings.TrimSpace(string(out))
	}
	mlWaitFor(ctx, t, 5*time.Minute, "the JobSet's pod running", func() (string, bool) {
		n := c.trainNode()
		return n, n != ""
	})
	return c
}

// applyExecutor renders the env's remediation objects through forge's own KCL
// module (forge.render of a Bundle with forge.Remediation{remediation}),
// pointed at the stub control plane and the imported image, and applies
// them. It returns the policy the executor runs.
func (c *mlrCluster) applyExecutor(t *testing.T, cpURL, remediation string) mlremediate.Policy {
	t.Helper()
	dir := t.TempDir()
	src := fmt.Sprintf(`import forge
_ct = forge.ClusterTarget {cluster = %q, namespace = "forge-ml", connected_cluster = "e2e"}
_out = forge.render(forge.Bundle {
    project = "e2e", env = "e2e", cluster_target = _ct
    control_plane = forge.ControlPlane {endpoint = %q}
    ml_stacks = [forge.MLStack {cluster = _ct, remediation = forge.Remediation {
        %s
        executor = forge.RemediationExecutor {image = %q, org_id = "org-e2e"}
    }}]
})
items = [m for m in _out.manifests if (m.metadata.labels and m.metadata.labels["forge.dev/component"] in ["ml-remediation", "ml-remediation-executor"]) or (m.kind == "Namespace" and m.metadata.name in ["forge-ml", "forge-ml-remediation"])]
`, c.kctx, cpURL, remediation, c.executorImage)
	file := filepath.Join(dir, "main.k")
	if err := os.WriteFile(file, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := kclrender.Run(dir, file, nil)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	var doc struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("render output: %v", err)
	}
	if len(doc.Items) < 8 {
		t.Fatalf("render gave %d objects, want the executor's", len(doc.Items))
	}
	var policy mlremediate.Policy
	for _, it := range doc.Items {
		if it["kind"] == "ConfigMap" {
			data, _ := it["data"].(map[string]any)
			_ = json.Unmarshal([]byte(data["policy.json"].(string)), &policy)
		}
	}
	list, _ := json.Marshal(map[string]any{"apiVersion": "v1", "kind": "List", "items": doc.Items})
	path := filepath.Join(dir, "manifests.json")
	_ = os.WriteFile(path, list, 0o600)
	c.kubectl("apply", "-f", path)
	c.kubectl("-n", "forge-ml-remediation", "rollout", "status", "deployment/forge-ml-remediator", "--timeout", "5m")
	return policy
}

func (c *mlrCluster) plantGPUProblem(t *testing.T, node string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	patch := fmt.Sprintf(`{"status":{"conditions":[{"type":"GPUProblem","status":"True","reason":"XidCritical","message":"forge e2e","lastHeartbeatTime":%q,"lastTransitionTime":%q}]}}`, now, now)
	c.kubectl("patch", "node", node, "--subresource=status", "--type=strategic", "-p", patch)
}

// TestE2ENightlyMLRemediationExecutorRecommend runs the executor's image, rendered
// by forge's KCL in recommend, on a k3d cluster with fake GPUs and a JobSet,
// against a stub control plane on the host, and proves:
//
//   - it exchanges its projected ServiceAccount token and pulls work;
//
//   - a planted GPUProblem=True on the run's node produces proposed reports
//     carrying the planner's action ids (the cordon, and replace and resume
//     naming the JobSet's UID and attempt);
//
//   - the cluster is unchanged: the node is schedulable and unannotated and
//     the run's pod still runs. Its record is Events only.
//
//     FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 40m -run TestE2ENightlyMLRemediationExecutorRecommend ./internal/cli/
func TestE2ENightlyMLRemediationExecutorRecommend(t *testing.T) {
	c := newMLRCluster(t, "fmlx", 1)
	cp := startMLRStubCP(t)
	policy := c.applyExecutor(t, cp.URL, `mode = "recommend"`)
	if policy.Mode != "recommend" || policy.Cluster != c.kctx {
		t.Fatalf("rendered policy = %+v", policy)
	}
	mlWaitFor(c.ctx, t, 3*time.Minute, "the executor's token exchange and first pull", func() (string, bool) {
		ex, pulls, _ := cp.snapshot()
		return fmt.Sprintf("exchanges %d pulls %d", ex, pulls), ex > 0 && pulls > 0
	})

	node := c.trainNode()
	attemptLabel := strings.TrimSpace(c.kubectl("-n", "research", "get", "pods", "-l", "jobset.sigs.k8s.io/jobset-name=train",
		"-o", `jsonpath={.items[0].metadata.labels.jobset\.sigs\.k8s\.io/restart-attempt}`))
	attempt, _ := strconv.Atoi(attemptLabel)
	c.plantGPUProblem(t, node)

	subject := mlremediate.Subject{Kind: "Node", Name: node}
	want := map[string]string{
		mlremediate.DoCordonNode: mlremediate.ActionID(c.kctx, mlremediate.TriggerGPUError, subject, "", 0, mlremediate.DoCordonNode),
		mlremediate.DoReplace:    mlremediate.ActionID(c.kctx, mlremediate.TriggerGPUError, subject, c.jobsetUID, attempt, mlremediate.DoReplace),
		mlremediate.DoResume:     mlremediate.ActionID(c.kctx, mlremediate.TriggerGPUError, subject, c.jobsetUID, attempt, mlremediate.DoResume),
	}
	mlWaitFor(c.ctx, t, 3*time.Minute, "proposed reports with the planner's ids", func() (string, bool) {
		_, _, rs := cp.snapshot()
		got := map[string]bool{}
		for _, r := range rs {
			if r.Transition == mlremediator.TransitionProposed && want[r.Action.Do] == r.Action.ID {
				got[r.Action.Do] = true
			}
		}
		return fmt.Sprintf("%d reports, matched %v", len(rs), got), len(got) == 3
	})
	_, _, rs := cp.snapshot()
	for _, r := range rs {
		if r.Transition != mlremediator.TransitionProposed {
			t.Errorf("recommend reported %s for %s", r.Transition, r.Action.Do)
		}
	}

	// The cluster is unchanged, a few plan cycles after the proposals.
	// forge:lint-disable-next-line forge-test-fixed-sleep: proving an absence (no cordon follows); there is no event to wait for
	time.Sleep(5 * time.Second)
	if u := strings.TrimSpace(c.kubectl("get", "node", node, "-o", "jsonpath={.spec.unschedulable}")); u == "true" {
		t.Errorf("recommend cordoned %s", node)
	}
	if a := strings.TrimSpace(c.kubectl("get", "node", node, "-o", `jsonpath={.metadata.annotations.forge\.dev/remediation}`)); a != "" {
		t.Errorf("recommend annotated %s: %s", node, a)
	}
	if n := c.trainNode(); n != node {
		t.Errorf("the run's pod moved or stopped: on %q, was %q", n, node)
	}
	evs := c.kubectl("get", "events", "-A", "--field-selector", "reason=ForgeRemediation", "-o", "name")
	if len(strings.Fields(evs)) < 3 {
		t.Errorf("ForgeRemediation events: %q", evs)
	}
}
