package mlrecs

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

// raySnap is a GPU cluster with node health and a DCGM exporter (so the
// proposal is about Ray alone), KubeRay's CRDs with rayObjects objects of
// each, and the given controllers.
func raySnap(rayObjects int, deployments ...appsv1.Deployment) *mldiscover.Snapshot {
	return snap(func(s *mldiscover.Snapshot) {
		s.Context = "k3d-gpu"
		s.Nodes = []corev1.Node{gpuNode("g1", mldiscover.ResourceNVIDIAGPU, "8", npd)}
		s.DaemonSets = []appsv1.DaemonSet{daemonSet("gpu-operator", "nvidia-dcgm-exporter", "nvcr.io/nvidia/k8s/dcgm-exporter:4.4.1-4.6.0-ubuntu22.04", true)}
		s.APIGroups = []string{"ray.io"}
		s.CRDs = rayCRDs
		s.CustomResources = map[string]int{}
		for _, crd := range rayCRDs[:2] {
			s.CustomResources[crd] = rayObjects
		}
		s.Deployments = deployments
	})
}

var theirKubeRay = deployment("ray-system", "kuberay-operator", "quay.io/kuberay/operator:v1.8.0", nil)

// proposeRayApplied is the ml.k with the ray-operator-missing finding's
// install applied, and that finding.
func proposeRayApplied(t *testing.T, s *mldiscover.Snapshot) (string, []Finding) {
	t.Helper()
	inv := mldiscover.Discover(s)
	fs := Evaluate(s, inv, Options{})
	return propose(inv, fs, ProposeOptions{}, map[string]bool{"ray-operator-missing": true}), byID(fs, "ray-operator-missing")
}

// Ray objects nothing reconciles: the finding proposes forge's tested
// KubeRay chart, with the reason the KCL requires of an adopt-only kind.
func TestProposeInstallsTheTestedKubeRayChart(t *testing.T) {
	mlk, f := proposeRayApplied(t, raySnap(2))
	if len(f) != 1 || f[0].Fix.Kind != FixKCL || !strings.Contains(f[0].Fix.Summary, "--target kuberay-operator") {
		t.Fatalf("finding: %+v", f)
	}
	c, _ := mldiscover.TestedChartFor(mldiscover.KindKubeRay)
	for _, w := range []string{
		"training = [\n        forge.Install {\n            kind = \"kuberay\"",
		`reason = "Ray objects exist on this cluster and no KubeRay operator reconciles them (finding ray-operator-missing)"`,
		`name = "` + c.Name + `"`, `repo = "` + c.Repo + `"`, `chart = "` + c.Chart + `"`, `version = "` + c.Version + `"`,
		`namespace = "` + c.Namespace + `"`, `delivery = "bootstrap"`, "values = " + c.Values,
		"skill deploy/ray",
	} {
		if !strings.Contains(mlk, w) {
			t.Errorf("missing %q in:\n%s", w, mlk)
		}
	}
	if strings.Contains(mlk, "oci = ") {
		t.Errorf("KubeRay publishes no OCI chart, yet:\n%s", mlk)
	}
}

// Without the finding applied the Install is written, commented out: forge
// never installs KubeRay by default.
func TestProposeKubeRaySuggestionIsCommentedOut(t *testing.T) {
	s := raySnap(1)
	inv := mldiscover.Discover(s)
	mlk := Propose(inv, Evaluate(s, inv, Options{}), ProposeOptions{})
	if !strings.Contains(mlk, "# Suggested for finding ray-operator-missing: uncomment to install.") ||
		!strings.Contains(mlk, `# forge.Install {`) || strings.Contains(mlk, "\n        forge.Install {") {
		t.Errorf("want the KubeRay install commented out:\n%s", mlk)
	}
}

// Leftover CRDs with no objects, or a running operator, propose nothing.
func TestRayOperatorMissingNeedsRayObjectsAndNoOperator(t *testing.T) {
	for name, s := range map[string]*mldiscover.Snapshot{
		"crds, no objects":   raySnap(0),
		"operator runs":      raySnap(3, theirKubeRay),
		"forge's runs":       raySnap(3, forgeOwned(theirKubeRay, "kuberay-operator-1.8.0")),
		"no ray on the node": snap(func(s *mldiscover.Snapshot) { s.Context = "k3d-gpu" }),
	} {
		if f := byID(eval(s), "ray-operator-missing"); len(f) != 0 {
			t.Errorf("%s: %+v", name, f)
		}
	}
}

// A running KubeRay is adopted, never installed beside.
func TestProposeAdoptsRunningKubeRay(t *testing.T) {
	s := raySnap(3, theirKubeRay)
	inv := mldiscover.Discover(s)
	mlk := Propose(inv, Evaluate(s, inv, Options{}), ProposeOptions{})
	for _, w := range []string{
		`training = [forge.Adopt {kind = "kuberay", namespace = "ray-system", version = "v1.8.0"}]`,
		`"kuberay"`, // observed
	} {
		if !strings.Contains(mlk, w) {
			t.Errorf("missing %q in:\n%s", w, mlk)
		}
	}
	if strings.Contains(mlk, `kind = "kuberay"`+"\n") {
		t.Errorf("an install beside the running operator:\n%s", mlk)
	}
}

// A KubeRay forge installed is written as its Install again, with a reason
// the owner restates: the KCL refuses an adopt-only Install without one.
func TestProposeKeepsForgeKubeRayWithAReason(t *testing.T) {
	mlk := Propose(mldiscover.Discover(raySnap(1, forgeOwned(theirKubeRay, "kuberay-operator-1.8.0"))), nil, ProposeOptions{})
	for _, w := range []string{"kind = \"kuberay\"\n", "reason = " + `"` + forgeOwnedReason + `"`, `repo = "https://ray-project.github.io/kuberay-helm/"`} {
		if !strings.Contains(mlk, w) {
			t.Errorf("missing %q in:\n%s", w, mlk)
		}
	}
}

// The proposal markers in kcl/tests/positive_ml_discover_ray.k: what is
// between them is what Propose writes after `import forge`, and the fixture
// renders it through forge's real KCL module
// (internal/templates TestKCLModule_PositiveAssertions).
const rayFixture = "positive_ml_discover_ray.k"

// TestRayProposalFixture holds the KCL fixture to the proposal for a
// cluster whose RayJobs no operator runs, with the finding's install
// applied. -update rewrites it.
func TestRayProposalFixture(t *testing.T) {
	mlk, _ := proposeRayApplied(t, raySnap(2))
	holdFixture(t, rayFixture, mlk, "TestRayProposalFixture")
}

// tail is what a proposal writes after its stack: the scrapes and the
// inventory objects.
func tail(mlk string) string {
	if i := strings.Index(mlk, "\n}]\n"); i >= 0 {
		return mlk[i:]
	}
	return ""
}

// The KubeRay operator's scrape, exactly as deploy/ray's template writes it,
// and the Ray objects on the inventory: for forge's suggested Install
// (commented out with it, active when applied) and for an adopted operator
// (with the found workload's selector).
func TestProposeScrapesKubeRayAndDeclaresRayObjects(t *testing.T) {
	scrape := func(ns, selector string) []string {
		return []string{
			`service_name = "kuberay", scope = "platform", cluster = "k3d-gpu"`,
			`namespaces = ["` + ns + `"], selector = ` + selector,
			`metrics = [forge.MetricsScrape {port = 8080, allow = "kuberay_.*"}]`,
		}
	}
	objects := []string{`group = "ray.io", resource = "rayjobs"`, `group = "ray.io", resource = "rayclusters"`,
		`forge.InventoryList {path = "spec.workerGroupSpecs", fields = ["groupName", "replicas", "minReplicas",`}

	applied, _ := proposeRayApplied(t, raySnap(2))
	for _, w := range append(scrape("kuberay-system", `{"app.kubernetes.io/name": "kuberay-operator"}`), objects...) {
		if !strings.Contains(tail(applied), w) {
			t.Errorf("applied: missing %q in:\n%s", w, tail(applied))
		}
	}
	if strings.Contains(tail(applied), "# forge.") {
		t.Errorf("applied: a scrape or object still commented out:\n%s", tail(applied))
	}
	if !strings.Contains(applied, "\n"+InventoryObjectsList+" = [\n    # kuberay\n    forge.InventoryObject {") {
		t.Errorf("applied: want the Ray objects declared:\n%s", tail(applied))
	}

	s := raySnap(2)
	inv := mldiscover.Discover(s)
	off := tail(Propose(inv, Evaluate(s, inv, Options{}), ProposeOptions{}))
	for _, w := range []string{
		"# Suggested for finding ray-operator-missing: uncomment with its install.\n    # forge.Telemetry {",
		"# kuberay, suggested for finding ray-operator-missing: uncomment with its install.\n    # forge.InventoryObject {",
	} {
		if !strings.Contains(off, w) {
			t.Errorf("suggested: missing %q in:\n%s", w, off)
		}
	}
	if on, commented := declared(off); len(on) != 0 || strings.Join(commented, ",") != "rayjobs,rayclusters" ||
		strings.Contains(off, "\n        service_name = \"kuberay\"") {
		t.Errorf("suggested: want the scrape and objects commented out with the install:\n%s", off)
	}

	adopted := tail(Propose(mldiscover.Discover(raySnap(3, theirKubeRay)), nil, ProposeOptions{}))
	for _, w := range append(scrape("ray-system", `{"app": "kuberay-operator"}`), objects...) {
		if !strings.Contains(adopted, w) {
			t.Errorf("adopted: missing %q in:\n%s", w, adopted)
		}
	}
}
