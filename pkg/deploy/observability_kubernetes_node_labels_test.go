package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

// Every Node label an accelerator fleet is read from ships: the ones
// `forge ml discover` reads and the ones control-plane's mlfleet reads
// (internal/mlfleet/assemble.go: GFD product, count, memory, CUDA driver
// and runtime, sharing and MIG strategy, pool, instance type, zone,
// region, capacity type). A label outside the set does not.
func TestInventoryNodeLabelsCoverTheFleetsReads(t *testing.T) {
	re := regexp.MustCompile(inventoryNodeLabelRE(nil))
	ships := []string{
		mldiscover.LabelGFDProduct, mldiscover.LabelGFDPresent, mldiscover.LabelGFDReplicas, mldiscover.LabelGFDSharingStrategy,
		mldiscover.LabelMIGConfig, mldiscover.LabelMIGConfigState,
		mldiscover.LabelCUDADriverMajor, mldiscover.LabelCUDADriverMinor, mldiscover.LabelCUDADriverRev, mldiscover.LabelCUDADriverFull,
		mldiscover.LabelGKEAccelerator, mldiscover.LabelGKETPUAccelerator, mldiscover.LabelGKEGPUSharing, mldiscover.LabelGKEGPUPartitionSize,
		mldiscover.LabelGKENodePool, mldiscover.LabelGKEImageStreaming, mldiscover.LabelEKSNodeGroup, mldiscover.LabelEKSComputeType,
		mldiscover.LabelKarpenterNodePool, mldiscover.LabelAKSAgentPool, mldiscover.LabelAgentPool,
		mldiscover.LabelInstanceType, mldiscover.LabelInstanceTypeBeta, mldiscover.LabelRegion, mldiscover.LabelZone,
		mldiscover.LabelAMDProductName, mldiscover.LabelAMDProductNameBeta,
		// control-plane internal/mlfleet.
		"nvidia.com/gpu.count", "nvidia.com/gpu.memory", "nvidia.com/cuda.runtime-version.full",
		"nvidia.com/cuda.runtime.major", "nvidia.com/cuda.runtime.minor", "nvidia.com/mig.strategy",
		"run.ai/simulated-gpu-node-pool", "kubernetes.azure.com/cluster", "cloud.google.com/gke-tpu-topology",
		"cloud.google.com/gke-gpu-driver-version", "cloud.google.com/gke-os-distribution",
		"amd.com/gpu.family", "amd.com/gpu.vram",
	}
	for k := range mldiscover.SpotLabels {
		ships = append(ships, k)
	}
	for _, k := range ships {
		if !re.MatchString(k) {
			t.Errorf("Node label %s does not ship", k)
		}
	}
	for _, k := range []string{"acme.io/token", "kubernetes.io/hostname", "nvidia.com", "xnvidia.com/gpu.product",
		"cloud.google.com/gke-nodepool-x", "node.kubernetes.io/instance-type.x", "feature.node.kubernetes.io/cpu-cpuid.AVX"} {
		if re.MatchString(k) {
			t.Errorf("Node label %s ships", k)
		}
	}
	if extra := regexp.MustCompile(inventoryNodeLabelRE([]string{"acme.io/rack"})); !extra.MatchString("acme.io/rack") || extra.MatchString("acme.io/rackx") {
		t.Error("a declared node label is not matched exactly")
	}
}

// The Node label statements apply to Node rows only, and the projection
// never sees a Node's labels before they are cut to the shipped keys.
func TestInventoryNodeLabelStatementsAreNodeOnly(t *testing.T) {
	var node []string
	for _, group := range inventoryStatements(trainingObjects(), "acme.io/rack") {
		for _, v := range group.(map[string]any)["statements"].([]any) {
			if s := v.(string); strings.Contains(s, `log.cache["node_labels"]`) {
				node = append(node, s)
			}
		}
	}
	if len(node) != 3 {
		t.Fatalf("node label statements = %d, want 3: %v", len(node), node)
	}
	if !strings.HasSuffix(node[0], ` and log.attributes["k8s.resource.name"] == "nodes"`) {
		t.Errorf("node labels are read off rows other than Nodes: %s", node[0])
	}
	if !strings.HasPrefix(node[1], "keep_matching_keys(") || !strings.Contains(node[1], `acme\\.io/rack`) {
		t.Errorf("node labels are not cut to the shipped keys before the projection: %s", node[1])
	}
	if !strings.HasPrefix(node[2], `set(log.cache["out"]["metadata"]["labels"], `) {
		t.Errorf("third node label statement = %s", node[2])
	}
}

// The record kcl/render.k writes with node_labels decodes whole
// (kcl/tests/positive_observability_kubernetes_inventory.k pins the KCL
// side).
func TestKubernetesInventoryNodeLabelsDecodeTheRenderedRecord(t *testing.T) {
	var s ObservabilityAgentSpec
	rec := `{"kubernetesInventory": {"cluster": "gpu", "nodeInterval": "60s", "workloadInterval": "300s", "events": true, "nodeLabels": ["acme.io/rack"]}}`
	if err := yaml.Unmarshal([]byte(rec), &s); err != nil {
		t.Fatal(err)
	}
	if s.KubernetesInventory == nil || !reflect.DeepEqual(s.KubernetesInventory.NodeLabels, []string{"acme.io/rack"}) {
		t.Errorf("decoded %+v", s.KubernetesInventory)
	}
	inv := *s.KubernetesInventory
	inv.NodeLabels = []string{""}
	if _, err := kubernetesInventorySpec().ClusterCollectorConfig(inv); err == nil || !strings.Contains(err.Error(), "empty node label") {
		t.Errorf("an empty node label key was accepted: %v", err)
	}
}

// The projection run by the pinned collector image over a GPU Node and a
// Deployment carrying the same labels: the Node keeps its accelerator,
// pool, zone and declared labels beside the built-in ones and drops the
// rest; the Deployment keeps only the built-in ones.
func TestClusterCollectorKeepsNodeAcceleratorLabelsInTheCollector(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the pinned collector image in docker; runs in task test")
	}
	s := kubernetesInventorySpec()
	inv := *s.KubernetesInventory
	inv.NodeLabels = []string{"acme.io/rack"}
	cfgYAML, err := s.ClusterCollectorConfig(inv)
	if err != nil {
		t.Fatal(err)
	}
	doc := parseCollector(t, cfgYAML)
	labels := `{"nvidia.com/gpu.product":"NVIDIA-H100-80GB-HBM3","nvidia.com/gpu.count":"8","nvidia.com/mig.config.state":"success",` +
		`"amd.com/gpu.family":"MI300","cloud.google.com/gke-nodepool":"a3-pool","topology.kubernetes.io/zone":"us-central1-a",` +
		`"app.kubernetes.io/name":"gpu","acme.io/rack":"r12","acme.io/token":"LABEL-SECRET","kubernetes.io/hostname":"HOSTNAME-LABEL"}`
	rows := []string{
		`{"res":"nodes","body":{"kind":"Node","apiVersion":"v1","metadata":{"name":"gpu-1","labels":` + labels + `}}}`,
		`{"res":"deployments","body":{"kind":"Deployment","apiVersion":"apps/v1","metadata":{"name":"api","namespace":"prod","labels":` + labels + `}}}`,
		`{"res":"nodes","body":{"kind":"Node","apiVersion":"v1","metadata":{"name":"plain","labels":{"acme.io/token":"LABEL-SECRET"}}}}`,
	}
	in := filepath.Join(t.TempDir(), "in")
	if err := os.Mkdir(in, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(in, "objects.log"), []byte(strings.Join(rows, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := collectorDoc{Receivers: map[string]map[string]any{"filelog": {
		"include": []string{"/in/*.log"},
		"operators": []any{
			map[string]any{"type": "json_parser", "parse_to": "attributes"},
			map[string]any{"type": "move", "from": "attributes.body", "to": "body"},
			map[string]any{"type": "move", "from": "attributes.res", "to": `attributes["k8s.resource.name"]`},
		},
	}}}
	raw, logs := runCollectorFile(t, cfg, map[string]any{inventoryProcessor: doc.Processors[inventoryProcessor]}, []string{inventoryProcessor}, in, "/in", "plain")
	bodies := exportedBodies(t, raw)
	if len(bodies) != len(rows) {
		t.Fatalf("collector exported %d records, want %d:\n%s\ncollector logs:\n%s", len(bodies), len(rows), raw, logs)
	}
	got := map[string]string{}
	for _, b := range bodies {
		meta := b["body"].(map[string]any)["metadata"].(map[string]any)
		j, _ := json.Marshal(meta["labels"])
		got[meta["name"].(string)] = string(j)
	}
	want := map[string]string{
		"gpu-1": `{"acme.io/rack":"r12","amd.com/gpu.family":"MI300","app.kubernetes.io/name":"gpu","cloud.google.com/gke-nodepool":"a3-pool",` +
			`"nvidia.com/gpu.count":"8","nvidia.com/gpu.product":"NVIDIA-H100-80GB-HBM3","nvidia.com/mig.config.state":"success","topology.kubernetes.io/zone":"us-central1-a"}`,
		"api":   `{"app.kubernetes.io/name":"gpu"}`,
		"plain": `null`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("labels shipped = %v\nwant %v", got, want)
	}
	for _, secret := range []string{"LABEL-SECRET", "HOSTNAME-LABEL"} {
		if strings.Contains(raw, secret) {
			t.Errorf("exported %s", secret)
		}
	}
}
