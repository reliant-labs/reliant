package lint

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/kclvendor"
	"github.com/reliant-labs/forge/internal/lint/secrets"
)

func TestInventoryAdopted(t *testing.T) {
	for text, want := range map[string]bool{
		"kubernetes_inventory = forge.KubernetesInventory {}": true,
		"# forge.KubernetesInventory {}":                      false,
		"kubernetes_inventory = None":                         false,
	} {
		if got := inventoryAdopted([]secrets.SourceFile{{Path: "a.k", Text: text}}); got != want {
			t.Errorf("%q: adopted=%v, want %v", text, got, want)
		}
	}
}

func TestInventoryLaneIsRegistered(t *testing.T) {
	found := false
	for _, s := range lintPipeline() {
		if s.name == "kubernetes inventory lint" {
			found = true
			if !s.gates || s.scope != scopeByFile {
				t.Errorf("kubernetes inventory lint: gates=%v scope=%v, want a gating lane scoped by file", s.gates, s.scope)
			}
		}
	}
	if !found {
		t.Fatal("kubernetes inventory lint is not in the forge lint pipeline")
	}
	ro, ok := lintRollouts[ruleInventoryDeadDeclaration]
	if !ok || ro.IntroducedIn != "v1.33.0" || ro.GatesFrom != "v1.34.0" {
		t.Errorf("%s: rollout %+v, want a warn-first row introduced in v1.33.0 gating from v1.34.0", ruleInventoryDeadDeclaration, ro)
	}
}

func TestInventoryRolloutWarnsOnUpgradeFromV132(t *testing.T) {
	ro := lintRollouts[ruleInventoryDeadDeclaration]
	// v1.32.0 did not carry this rule. Upgrading to its first release
	// must warn, even with the previous pin known.
	if g := graceFor(ro, "v1.33.0", "v1.32.0", true, "v1.33.0"); g == nil {
		t.Fatal("upgrading from v1.32.0 to v1.33.0 must warn, not gate")
	}
}

const inventoryMainK = `import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "gpu", namespace = "acme"}
output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    cluster_target = _gpu
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _gpu}}]
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
        agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = [
            forge.InventoryObject {
                group = "kueue.x-k8s.io", resource = "clusterqueues"
                fields = [
                    "spec.cohort"
                    "status.flavorsUsage.resources"
                ]
                lists = [forge.InventoryList {path = "status.flavorsUsage", fields = ["name"]}]
            }
        ]}}
    }
})
`

// The lane renders each env and reports a dead inventory declaration as an
// error (the warn-first rollout makes it a warning until it gates), on the
// KCL line that names its path.
func TestInventoryLaneJudgesARenderedEnv(t *testing.T) {
	if testing.Short() {
		t.Skip("renders KCL; runs in task test")
	}
	t.Cleanup(kclvendor.SetCacheDirForTest(t.TempDir()))
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"forge.yaml":            "name: acme\nmodule_path: github.com/acme/acme\n",
		"deploy/kcl/kcl.mod":    secretsKCLMod,
		"deploy/kcl/dev/main.k": inventoryMainK,
	})
	res := inventoryFindings(context.Background(), root, &config.ProjectConfig{})
	if !res.adopted || res.envs != 1 || len(res.unrendered) != 0 {
		t.Fatalf("adopted=%v envs=%d unrendered=%v", res.adopted, res.envs, res.unrendered)
	}
	if len(res.findings) != 1 {
		t.Fatalf("findings: %+v", res.findings)
	}
	f := res.findings[0]
	if f.Rule != ruleInventoryDeadDeclaration || f.Severity != "error" || f.File != "deploy/kcl/dev/main.k" {
		t.Errorf("finding %+v", f)
	}
	if line := mainKLineIn(t, filepath.Join(root, "deploy/kcl/dev/main.k"), `"status.flavorsUsage.resources"`); f.Line != line {
		t.Errorf("anchored at line %d, want the field at %d", f.Line, line)
	}
	if !strings.Contains(f.Message, `field "status.flavorsUsage.resources" lies inside list status.flavorsUsage`) || !strings.Contains(f.Message, `cluster "gpu"`) {
		t.Errorf("message %q", f.Message)
	}

	// A project with no KubernetesInventory is not rendered.
	clean := t.TempDir()
	writeTree(t, clean, map[string]string{"deploy/kcl/dev/main.k": "this would not render\n"})
	if res := inventoryFindings(context.Background(), clean, &config.ProjectConfig{}); res.adopted || len(res.findings) != 0 {
		t.Errorf("a project without an inventory: %+v", res)
	}
}
