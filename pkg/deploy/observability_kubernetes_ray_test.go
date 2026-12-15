package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// rayObjects are the objects a Ray run is derived from (RayJobs, and the
// RayClusters they create or that run alone), with the fields the skill
// deploy/ray documents for them, plus Kueue's Workloads as the training set
// declares them (a cluster where Kueue admits RayJobs). They are data: the
// schema knows nothing about Ray.
func rayObjects() []InventoryObject {
	owners := InventoryList{Path: "metadata.ownerReferences", Fields: []string{"apiVersion", "kind", "name", "uid"}, Max: 4}
	return []InventoryObject{
		trainingObjects()[0], // Kueue's workloads
		{Group: "ray.io", Resource: "rayjobs", Mode: "watch",
			Fields: []string{"spec.suspend", "spec.backoffLimit", "spec.shutdownAfterJobFinishes", "spec.submissionMode",
				"status.jobStatus", "status.jobDeploymentStatus", "status.reason", "status.rayClusterName", "status.jobId",
				"status.startTime", "status.endTime", "status.failed", "status.succeeded"},
			Labels: []string{"kueue.x-k8s.io/queue-name"}},
		{Group: "ray.io", Resource: "rayclusters", Mode: "watch",
			Fields: []string{"spec.rayVersion", "spec.suspend", "status.reason",
				"status.desiredWorkerReplicas", "status.readyWorkerReplicas", "status.availableWorkerReplicas",
				"status.desiredCPU", "status.desiredGPU", "status.desiredMemory"},
			Labels: []string{"kueue.x-k8s.io/queue-name", "ray.io/originated-from-crd"},
			Lists:  []InventoryList{owners, {Path: "spec.workerGroupSpecs", Fields: []string{"groupName", "replicas", "minReplicas", "maxReplicas"}, Max: 4}}},
	}
}

func rayInventorySpec() ObservabilityAgentSpec {
	s := kubernetesInventorySpec()
	inv := *s.KubernetesInventory
	inv.Objects = rayObjects()
	s.KubernetesInventory = &inv
	return s
}

// The Ray objects' collector config, goldened: a control plane's e2e builds
// the same config from the pinned forge (control-plane e2e/ml_ray).
func TestRenderKubernetesInventoryRayObjectsGolden(t *testing.T) {
	s := rayInventorySpec()
	got, err := s.ClusterCollectorConfig(*s.KubernetesInventory)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", "cluster_collector_ray_objects.golden.yaml")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (regenerate with -update)", err)
	}
	if !bytes.Equal(want, []byte(got)) {
		t.Errorf("%s differs from the render (-update to accept):\n--- got\n%s", path, got)
	}
}

// The Ray objects' collector config stays inside the original 256 KiB guard
// (a quarter of a ConfigMap), and with the training set beside it on one
// cluster inside half a ConfigMap. A field the skill adds that grows it past
// either makes the projection cheaper, or the field goes.
func TestRayCollectorConfigStaysSmall(t *testing.T) {
	s := rayInventorySpec()
	cfg, err := s.ClusterCollectorConfig(*s.KubernetesInventory)
	if err != nil {
		t.Fatal(err)
	}
	const rayBudget, bothBudget = 256 << 10, 512 << 10
	if len(cfg) > rayBudget {
		t.Errorf("the Ray objects' collector config is %d bytes, over the %d budget", len(cfg), rayBudget)
	}
	both := *s.KubernetesInventory
	both.Objects = append(trainingObjects(), rayObjects()[1:]...)
	cfg, err = s.ClusterCollectorConfig(both)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg) > bothBudget {
		t.Errorf("the training and Ray objects' collector config is %d bytes, over the %d budget (a ConfigMap holds 1 MiB)", len(cfg), bothBudget)
	}
}

// The Ray objects' rows: the receiver watches both resources, and the
// ClusterRole grows by exactly ray.io/rayjobs and ray.io/rayclusters.
func TestClusterCollectorWatchesRayObjects(t *testing.T) {
	s := rayInventorySpec()
	cfgYAML, err := s.ClusterCollectorConfig(*s.KubernetesInventory)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := yaml.Unmarshal([]byte(cfgYAML), &cfg); err != nil {
		t.Fatal(err)
	}
	var watched []string
	for _, o := range cfg["receivers"].(map[string]any)["k8sobjects"].(map[string]any)["objects"].([]any) {
		m := o.(map[string]any)
		if g, _ := m["group"].(string); g == "ray.io" {
			watched = append(watched, m["name"].(string)+"/"+m["mode"].(string))
		}
	}
	if got := strings.Join(watched, ","); got != "rayjobs/watch,rayclusters/watch" {
		t.Errorf("ray.io objects watched = %s", got)
	}
	objs, err := RenderObservabilityAgent(s, agentCtx)
	if err != nil {
		t.Fatal(err)
	}
	var role []byte
	for _, o := range objs {
		if o.GetKind() == "ClusterRole" && o.GetName() == "forge-observability-"+ClusterCollectorName {
			role, _ = yaml.Marshal(o.Object)
		}
	}
	for _, want := range []string{"ray.io", "rayjobs", "rayclusters"} {
		if !bytes.Contains(role, []byte(want)) {
			t.Errorf("the cluster collector's ClusterRole lacks %s:\n%s", want, role)
		}
	}
	if bytes.Contains(role, []byte("rayservices")) {
		t.Errorf("the ClusterRole grants an undeclared resource:\n%s", role)
	}
}
