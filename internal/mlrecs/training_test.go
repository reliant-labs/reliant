package mlrecs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

// trainingSnap is a GPU cluster with node health and a DCGM exporter (so
// the proposal is about training alone), one unfinished GPU Job and the
// given controllers.
func trainingSnap(deployments ...appsv1.Deployment) *mldiscover.Snapshot {
	return snap(func(s *mldiscover.Snapshot) {
		s.Context = "k3d-gpu"
		s.Nodes = []corev1.Node{gpuNode("g1", mldiscover.ResourceNVIDIAGPU, "8", npd)}
		s.DaemonSets = []appsv1.DaemonSet{daemonSet("gpu-operator", "nvidia-dcgm-exporter", "nvcr.io/nvidia/k8s/dcgm-exporter:4.4.1-4.6.0-ubuntu22.04", true)}
		s.Jobs = []batchv1.Job{gpuJob("ml", "train", nil, false)}
		s.Deployments = deployments
	})
}

var (
	theirJobSet  = deployment("jobset-system", "jobset-controller-manager", "registry.k8s.io/jobset/jobset:v0.13.1", nil)
	theirKueue   = deployment("kueue-system", "kueue-controller-manager", "registry.k8s.io/kueue/kueue:v0.21.0", nil)
	theirTrainer = deployment("kubeflow-system", "kubeflow-trainer-controller-manager", "ghcr.io/kubeflow/trainer/trainer-controller-manager:v2.4.0", nil)
)

func forgeOwned(d appsv1.Deployment, chart string) appsv1.Deployment {
	d.Labels = map[string]string{mldiscover.LabelComponentOwner: "acme.prod", mldiscover.LabelHelmChart: chart}
	return d
}

// proposeApplied is the ml.k with the gpu-jobs-bypass-queue finding's
// installs applied, and that finding.
func proposeApplied(t *testing.T, s *mldiscover.Snapshot) (string, []Finding) {
	t.Helper()
	inv := mldiscover.Discover(s)
	fs := Evaluate(s, inv, Options{})
	return propose(inv, fs, ProposeOptions{}, map[string]bool{"gpu-jobs-bypass-queue": true}), byID(fs, "gpu-jobs-bypass-queue")
}

// testedChartLines is how a proposal writes a tested chart's HelmChart.
func testedChartLines(kind string) []string {
	c, _ := mldiscover.TestedChartFor(kind)
	return []string{
		`name = "` + c.Name + `"`, `oci = "` + c.OCI + `"`, `version = "` + c.Version + `"`, `namespace = "` + c.Namespace + `"`,
		`delivery = "bootstrap"`,
	}
}

func TestProposeInstallsTheTestedTrainingCharts(t *testing.T) {
	mlk, f := proposeApplied(t, trainingSnap())
	if len(f) != 1 || !strings.Contains(f[0].Fix.Summary, "Kubeflow Trainer") || !strings.Contains(f[0].Fix.Summary, "which brings JobSet") {
		t.Fatalf("finding: %+v", f)
	}
	want := append(testedChartLines(mldiscover.KindKueue), testedChartLines(mldiscover.KindKubeflowTrainer)...)
	kueue, _ := mldiscover.TestedChartFor(mldiscover.KindKueue)
	want = append(want,
		"queue = forge.Install {",
		"training = [\n        forge.Install {\n            kind = \"kubeflow-trainer\"",
		"values = "+strings.Split(kueue.Values, "\n")[0],
		"Apply it after `--target kubeflow-trainer`",
	)
	for _, w := range want {
		if !strings.Contains(mlk, w) {
			t.Errorf("missing %q in:\n%s", w, mlk)
		}
	}
	if strings.Contains(mlk, jobsetOff) || strings.Contains(mlk, `kind = "jobset"`) {
		t.Errorf("no JobSet runs, yet the proposal leaves Trainer's out or installs one apart:\n%s", mlk)
	}
}

func TestProposeTrainerBesideARunningJobSet(t *testing.T) {
	mlk, f := proposeApplied(t, trainingSnap(theirJobSet))
	if len(f) != 1 || !strings.Contains(f[0].Fix.Summary, "bundled JobSet off") {
		t.Fatalf("finding: %+v", f)
	}
	for _, w := range []string{
		`forge.Adopt {kind = "jobset", namespace = "jobset-system", version = "v0.13.1"}`,
		"values = " + jobsetOff,
		`"jobset"`, // observed
	} {
		if !strings.Contains(mlk, w) {
			t.Errorf("missing %q in:\n%s", w, mlk)
		}
	}
}

func TestProposeAdoptsRunningQueueAndTrainer(t *testing.T) {
	s := trainingSnap(theirKueue, theirTrainer)
	inv := mldiscover.Discover(s)
	fs := Evaluate(s, inv, Options{})
	if f := byID(fs, "gpu-jobs-bypass-queue"); len(f) != 0 {
		t.Fatalf("Kueue runs, yet: %+v", f)
	}
	mlk := Propose(inv, fs, ProposeOptions{})
	for _, w := range []string{
		`queue = forge.Adopt {kind = "kueue", namespace = "kueue-system", version = "v0.21.0"}`,
		`training = [forge.Adopt {kind = "kubeflow-trainer", namespace = "kubeflow-system", version = "v2.4.0"}]`,
	} {
		if !strings.Contains(mlk, w) {
			t.Errorf("missing %q in:\n%s", w, mlk)
		}
	}
	if strings.Contains(mlk, "= forge.Install {") || strings.Contains(mlk, "        forge.Install {") {
		t.Errorf("an install beside what runs:\n%s", mlk)
	}
}

func TestProposeQueueOnlyWhereTrainerRuns(t *testing.T) {
	mlk, f := proposeApplied(t, trainingSnap(theirTrainer))
	if len(f) != 1 || strings.Contains(f[0].Fix.Summary, "Kubeflow Trainer for") {
		t.Fatalf("finding: %+v", f)
	}
	if !strings.Contains(mlk, "queue = forge.Install {") || strings.Contains(mlk, "kind = \"kubeflow-trainer\"\n") || strings.Contains(mlk, "Apply it after") {
		t.Errorf("want Kueue alone beside the running Trainer:\n%s", mlk)
	}
}

// A Trainer forge installed is written as its Install again, and the JobSet
// it brought as a subchart is part of it, not a second entry; a JobSet
// forge installed apart turns the subchart off.
func TestProposeKeepsForgeTrainerAndItsJobSet(t *testing.T) {
	trainer := forgeOwned(theirTrainer, "kubeflow-trainer-2.4.0")
	sub := forgeOwned(deployment("kubeflow-system", "jobset-controller", "registry.k8s.io/jobset/jobset:v0.13.0", nil), "jobset-0.13.0")
	sub.Labels["forge.dev/component"] = "ml-kubeflow-trainer"
	mlk := Propose(mldiscover.Discover(trainingSnap(trainer, sub)), nil, ProposeOptions{})
	if !strings.Contains(mlk, "training = [\n        forge.Install {\n            kind = \"kubeflow-trainer\"") ||
		strings.Contains(mlk, `kind = "jobset"`) || strings.Contains(mlk, jobsetOff) {
		t.Errorf("want the Trainer install alone, its subchart on:\n%s", mlk)
	}
	apart := forgeOwned(deployment("forge-ml", "jobset-controller-manager", "registry.k8s.io/jobset/jobset:v0.13.1", nil), "jobset-0.13.1")
	mlk = Propose(mldiscover.Discover(trainingSnap(trainer, apart)), nil, ProposeOptions{})
	if !strings.Contains(mlk, `kind = "jobset"`) || !strings.Contains(mlk, "values = "+jobsetOff) {
		t.Errorf("want the JobSet install and Trainer's subchart off:\n%s", mlk)
	}
}

func TestProposeKeepsStandaloneForgeJobSetInTrainerNamespace(t *testing.T) {
	for _, stamp := range []string{"", "ml-jobset"} {
		t.Run("component="+stamp, func(t *testing.T) {
			trainer := forgeOwned(theirTrainer, "kubeflow-trainer-2.4.0")
			trainer.Labels["forge.dev/component"] = "ml-kubeflow-trainer"
			jobset := forgeOwned(deployment(trainer.Namespace, "jobset-controller-manager", "registry.k8s.io/jobset/jobset:v0.13.0", nil), "jobset-0.13.0")
			jobset.Labels["forge.dev/component"] = stamp
			mlk := Propose(mldiscover.Discover(trainingSnap(trainer, jobset)), nil, ProposeOptions{})
			for _, want := range []string{`kind = "jobset"`, `kind = "kubeflow-trainer"`, "values = " + jobsetOff} {
				if !strings.Contains(mlk, want) {
					t.Errorf("missing %q: want both installs and Trainer's subchart off:\n%s", want, mlk)
				}
			}
		})
	}
}

// The proposal markers in kcl/tests/positive_ml_discover_training.k: what
// is between them is what Propose writes after `import forge` (the stack and
// the lists beside it), and the fixture renders it through forge's real KCL
// module (internal/templates TestKCLModule_PositiveAssertions).
const (
	trainingFixture     = "positive_ml_discover_training.k"
	trainingFixtureFrom = "# BEGIN forge ml discover proposal"
	trainingFixtureTo   = "# END forge ml discover proposal"
)

// TestTrainingProposalFixture holds the KCL fixture to the proposal for a
// cluster that runs GPU Jobs and JobSet but no queue, with the finding's
// installs applied. -update rewrites it.
func TestTrainingProposalFixture(t *testing.T) {
	mlk, _ := proposeApplied(t, trainingSnap(theirJobSet))
	holdFixture(t, trainingFixture, mlk, "TestTrainingProposalFixture")
}

// holdFixture holds the marked block of kcl/tests/<name> to the proposal
// mlk from its stack on; -update rewrites it.
func holdFixture(t *testing.T, name, mlk, test string) {
	t.Helper()
	from := strings.Index(mlk, "ml_stacks = [")
	if from < 0 || !strings.Contains(mlk, "\n}]\n") {
		t.Fatalf("no stack in:\n%s", mlk)
	}
	proposal := mlk[from:]
	path := filepath.Join("..", "..", "kcl", "tests", name)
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
	if src[i:j] == proposal {
		return
	}
	if *update {
		if err := os.WriteFile(path, []byte(src[:i]+proposal+src[j:]), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Errorf("%s is not what Propose writes; run `go test ./internal/mlrecs -run %s -update`.\n--- want ---\n%s", path, test, proposal)
}

// declared lists the resources a proposal's ml_inventory_objects declares,
// uncommented, and those it writes commented out.
func declared(mlk string) (on, off []string) {
	i := strings.Index(mlk, "\n"+InventoryObjectsList+" = [\n")
	if i < 0 {
		return nil, nil
	}
	for _, l := range strings.Split(mlk[i:], "\n") {
		t := strings.TrimSpace(l)
		commented := strings.HasPrefix(t, "# ")
		t = strings.TrimPrefix(t, "# ")
		if !strings.Contains(t, `resource = "`) || strings.HasPrefix(t, "forge.") {
			continue
		}
		r := t[strings.Index(t, `resource = "`)+len(`resource = "`):]
		r = r[:strings.Index(r, `"`)]
		if commented {
			off = append(off, r)
		} else {
			on = append(on, r)
		}
	}
	return on, off
}

// The training objects of deploy/training, for the add-ons the stack
// adopts or installs and only those: Kueue's queues where Kueue runs,
// JobSet's objects (with its Jobs and pods) where JobSet runs or Trainer
// brings it, TrainJobs where Trainer runs; a suggested install's commented
// out with it, never a resource twice.
func TestProposeDeclaresTheTrainingObjects(t *testing.T) {
	for _, tc := range []struct {
		name    string
		mlk     func() string
		on, off string
	}{
		{"adopted Kueue and Trainer", func() string {
			s := trainingSnap(theirKueue, theirTrainer)
			inv := mldiscover.Discover(s)
			return Propose(inv, Evaluate(s, inv, Options{}), ProposeOptions{})
		}, "workloads,clusterqueues,localqueues,jobsets,jobs,pods,trainjobs", ""},
		{"both suggested", func() string {
			s := trainingSnap()
			inv := mldiscover.Discover(s)
			return Propose(inv, Evaluate(s, inv, Options{}), ProposeOptions{})
		}, "", "workloads,clusterqueues,localqueues,jobsets,jobs,pods,trainjobs"},
		{"both applied", func() string { mlk, _ := proposeApplied(t, trainingSnap()); return mlk },
			"workloads,clusterqueues,localqueues,jobsets,jobs,pods,trainjobs", ""},
		{"JobSet adopted, the rest suggested", func() string {
			s := trainingSnap(theirJobSet)
			inv := mldiscover.Discover(s)
			return Propose(inv, Evaluate(s, inv, Options{}), ProposeOptions{})
		}, "jobsets,jobs,pods", "workloads,clusterqueues,localqueues,trainjobs"},
		{"no training add-on", func() string {
			return Propose(mldiscover.Discover(snap(func(s *mldiscover.Snapshot) { s.Context = "k3d-gpu" })), nil, ProposeOptions{})
		}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mlk := tc.mlk()
			on, off := declared(mlk)
			if strings.Join(on, ",") != tc.on || strings.Join(off, ",") != tc.off {
				t.Errorf("declared %v, commented out %v; want %q and %q:\n%s", on, off, tc.on, tc.off, tail(mlk))
			}
			if tc.on == "" && tc.off == "" && strings.Contains(mlk, InventoryObjectsList) {
				t.Errorf("an inventory list with no add-on:\n%s", tail(mlk))
			}
		})
	}
}
