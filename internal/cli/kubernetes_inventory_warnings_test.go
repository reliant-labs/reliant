package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/pkg/deploy"
)

const deadInventoryEnv = `import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "gpu", namespace = "acme"}
output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _gpu}}]
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
        agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = [
            forge.InventoryObject {
                group = "kueue.x-k8s.io", resource = "clusterqueues"
                fields = FIELDS
                lists = [forge.InventoryList {path = "status.flavorsUsage", fields = ["name"]}]
            }
        ]}}
    }
})
`

// A Kubernetes inventory declaration that validated before nested lists
// and ships nothing (a field inside a list it declares) renders, and
// forge env render warns for it, naming the path and how to declare it;
// one that ships warns nothing. kcl/tests
// positive_observability_inventory_dead_declarations.k pins the KCL half.
func TestKubernetesInventoryDeadDeclarationWarns(t *testing.T) {
	if testing.Short() {
		t.Skip("-short: renders KCL twice; runs in task test")
	}
	kclplugin.Register()
	const warn = `warning: forge.KubernetesInventory on "gpu": kubernetes inventory object kueue.x-k8s.io/clusterqueues: field "status.flavorsUsage.resources" lies inside list status.flavorsUsage, which ships only element by element: declare "resources" in that list's fields; it ships nothing, and still renders`
	for _, tc := range []struct {
		name, fields string
		wantWarn     bool
	}{
		{"dead", `["spec.cohort", "status.flavorsUsage.resources"]`, true},
		{"ships", `["spec.cohort"]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{
				"kcl.mod": "[package]\nname = \"deadinventory\"\nedition = \"v0.11.0\"\nversion = \"0.0.1\"\n",
				"main.k":  strings.Replace(deadInventoryEnv, "FIELDS", tc.fields, 1),
			}
			for f, c := range files {
				if err := os.WriteFile(filepath.Join(dir, f), []byte(c), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			out, err := kclrender.Run(dir, dir, nil)
			if err != nil {
				t.Fatalf("a declaration that validated before nested lists must render: %v", err)
			}
			entities, err := parseKCLEntities(out)
			if err != nil {
				t.Fatal(err)
			}
			if len(entities.KubernetesInventories) != 1 || entities.KubernetesInventories[0].Cluster != "gpu" {
				t.Fatalf("output.kubernetes_inventories = %+v, want the gpu cluster's", entities.KubernetesInventories)
			}
			var errOut bytes.Buffer
			if err := checkEnvTelemetry(&errOut, "prod", entities); err != nil {
				t.Fatalf("a dead inventory declaration must warn, never fail: %v", err)
			}
			if got := strings.Contains(errOut.String(), "forge.KubernetesInventory"); got != tc.wantWarn {
				t.Errorf("warned = %v, want %v:\n%s", got, tc.wantWarn, errOut.String())
			}
			if tc.wantWarn && !strings.Contains(errOut.String(), warn) {
				t.Errorf("warning text differs; want %q in:\n%s", warn, errOut.String())
			}
		})
	}
}

func TestKubernetesInventoryWarningsNameTheCluster(t *testing.T) {
	if w := kubernetesInventoryWarnings(nil); w != nil {
		t.Errorf("nil entities warned: %q", w)
	}
	inv := deploy.KubernetesInventory{Cluster: "gpu", NodeInterval: "60s", WorkloadInterval: "300s", Objects: []deploy.InventoryObject{
		{Group: "batch", Resource: "jobs", Mode: "watch", Fields: []string{"spec.template.spec.containers.image"}},
	}}
	w := kubernetesInventoryWarnings(&KCLEntities{KubernetesInventories: []deploy.KubernetesInventory{inv}})
	if len(w) != 1 || !strings.HasPrefix(w[0], `warning: forge.KubernetesInventory on "gpu": kubernetes inventory object batch/jobs: field "spec.template.spec.containers.image" lies inside list spec.template.spec.containers`) {
		t.Errorf("warnings = %q", w)
	}
}
