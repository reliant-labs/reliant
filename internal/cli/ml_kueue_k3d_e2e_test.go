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
)

// TestE2ENightlyKueueTestedValuesStartTheController installs forge's tested Kueue
// chart (mldiscover.TestedCharts) with exactly its tested values, evaluated
// from their KCL source, on a REAL k3d cluster, and proves the controller
// Deployment becomes Available with those values in its config. Kueue
// 0.21's config refuses an unknown field (waitForPodsReady.enable crash-looped
// it), so a value the controller does not know fails here, not in a user's
// cluster.
//
//	FORGE_E2E_REQUIRE_TOOLS=1 go test -tags e2e -count=1 -timeout 20m -run TestE2ENightlyKueueTestedValues ./internal/cli/
//
// The cluster is named uniquely and deleted by that exact name.
func TestE2ENightlyKueueTestedValuesStartTheController(t *testing.T) {
	if testing.Short() {
		t.Skip("creates a real k3d cluster")
	}
	requireTool(t, "k3d", "kubectl", "helm", "docker")
	requireDockerDaemon(t)
	requireK3dImages(t)

	kueue, ok := mldiscover.TestedChartFor(mldiscover.KindKueue)
	if !ok {
		t.Fatal("no tested Kueue chart")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "values.k"), []byte("values = "+kueue.Values+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := kclrender.Run(dir, filepath.Join(dir, "values.k"), nil)
	if err != nil {
		t.Fatalf("evaluate the tested Kueue values: %v", err)
	}
	var doc struct {
		Values json.RawMessage `json:"values"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Values) == 0 {
		t.Fatalf("tested Kueue values did not evaluate to an object (%v):\n%s", err, raw)
	}
	valuesFile := filepath.Join(dir, "values.json")
	if err := os.WriteFile(valuesFile, doc.Values, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// A cluster an earlier, killed run of this test left behind goes first.
	testdocker.ReapStaleK3d(t, "cli-k3d-ml-kueue", "fkue")
	name := fmt.Sprintf("fkue-%d", time.Now().UnixNano()%1_000_000_000)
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
		"--kubeconfig-update-default=false", "--kubeconfig-switch-context=false"}, testdocker.K3dRuntimeLabels("cli-k3d-ml-kueue")...))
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

	// Not helm --wait: a crash-looping controller is reported with its logs.
	runCluster(ctx, t, nil, "helm", "upgrade", "-i", kueue.Name, kueue.OCI, "--version", kueue.Version,
		"--kube-context", kctx, "--namespace", kueue.Namespace, "--create-namespace", "-f", valuesFile)
	deploy := "deployment/" + kueue.Name + "-controller-manager"
	if out, err := kubectl("-n", kueue.Namespace, "wait", deploy, "--for=condition=Available", "--timeout=6m"); err != nil {
		pods, _ := kubectl("-n", kueue.Namespace, "get", "pods", "-o", "wide")
		logs, _ := kubectl("-n", kueue.Namespace, "logs", deploy, "--all-containers", "--tail=40")
		prev, _ := kubectl("-n", kueue.Namespace, "logs", deploy, "--all-containers", "--previous", "--tail=40")
		t.Fatalf("Kueue %s with the tested values never became Available: %v\n%s\npods:\n%s\nlogs:\n%s\nprevious logs:\n%s",
			kueue.Version, err, out, pods, logs, prev)
	}

	// The controller runs with the tested values, not the chart's defaults.
	cfg, err := kubectl("-n", kueue.Namespace, "get", "configmap", kueue.Name+"-manager-config", "-o", "jsonpath={.data.controller_manager_config\\.yaml}")
	if err != nil {
		t.Fatalf("read the manager config: %v\n%s", err, cfg)
	}
	for _, want := range []string{"waitForPodsReady:", "timeout: 10m", "backoffLimitCount: 5", "trainer.kubeflow.org/trainjob", "- pod", "- deployment"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("the manager config lacks %q:\n%s", want, cfg)
		}
	}
}
