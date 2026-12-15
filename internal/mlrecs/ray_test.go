package mlrecs

import (
	"os"
	"path/filepath"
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

// The proposal markers in kcl/tests/positive_ml_discover_ray.k: the stack
// between them is what Propose writes, and the fixture renders it through
// forge's real KCL module (internal/templates TestKCLModule_PositiveAssertions).
const rayFixture = "positive_ml_discover_ray.k"

// TestRayProposalFixture holds the KCL fixture to the proposal for a
// cluster whose RayJobs no operator runs, with the finding's install
// applied. -update rewrites it.
func TestRayProposalFixture(t *testing.T) {
	mlk, _ := proposeRayApplied(t, raySnap(2))
	from, to := strings.Index(mlk, "ml_stacks = ["), strings.Index(mlk, "\n}]\n")
	if from < 0 || to < 0 {
		t.Fatalf("no stack in:\n%s", mlk)
	}
	stack := mlk[from:to+len("\n}]")] + "\n"
	path := filepath.Join("..", "..", "kcl", "tests", rayFixture)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i, j := strings.Index(src, trainingFixtureFrom), strings.Index(src, trainingFixtureTo)
	if i < 0 || j < i {
		t.Fatalf("%s lacks the %q … %q markers", path, trainingFixtureFrom, trainingFixtureTo)
	}
	i += strings.Index(src[i:], "\n") + 1
	if src[i:j] == stack {
		return
	}
	if *update {
		if err := os.WriteFile(path, []byte(src[:i]+stack+src[j:]), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("%s is not what Propose writes; run `go test ./internal/mlrecs -run TestRayProposalFixture -update`.\n--- want ---\n%s", path, stack)
}
