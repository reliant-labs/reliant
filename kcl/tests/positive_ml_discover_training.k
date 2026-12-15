"""
Positive test — the stack `forge ml discover` proposes for a cluster that
runs GPU Jobs and JobSet but no queue, with the gpu-jobs-bypass-queue
finding's installs applied, renders through forge's KCL module.

The stack between the markers is Propose's output, held to it by
internal/mlrecs TestTrainingProposalFixture (`go test ./internal/mlrecs -run
TestTrainingProposalFixture -update` rewrites it).

WHAT THIS PINS
  * Kueue and Kubeflow Trainer lower to bootstrap helm_charts on the stack's
    cluster at forge's tested versions and namespaces (internal/mldiscover
    TestedCharts), Kueue with its TrainJob integration and waitForPodsReady;
  * Trainer's bundled JobSet is off (jobset.install = False) because JobSet
    already runs, and is adopted, not installed.
"""

import forge
import forge.workloads as fw

# BEGIN forge ml discover proposal
ml_stacks = [forge.MLStack {
    cluster = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "forge-ml"}
    # What discovery found running that forge did not install: the KCL refuses
    # a forge.Install of any of these kinds.
    observed = [
        "dcgm-exporter"
        "jobset"
        "node-problem-detector"
        "nvidia-device-plugin"
    ]
    observed_at = "2026-11-25"
    accelerators = [
        # 8 × device (nvidia.com/gpu) on 1 node
        forge.Accelerators {
            vendor = "nvidia"
            metrics = forge.Adopt {kind = "dcgm-exporter", namespace = "gpu-operator", version = "4.4.1-4.6.0-ubuntu22.04"}
        }
    ]
    node_health = forge.Adopt {kind = "node-problem-detector"}
    queue = forge.Install {
        kind = "kueue"
        # It ships CRDs, so it is a bootstrap chart: apply it with `forge env deploy <env> --target kueue`.
        # forge's tested chart (skill deploy/training): TrainJob, JobSet, RayJob, RayCluster, batch Job,
        # Pod and Deployment integrations; all-or-nothing admission with PodsReadyTimeout evictions
        # requeued (5 tries).
        # Apply it after `--target kubeflow-trainer`, so Kueue finds the TrainJob CRD when it starts.
        chart = forge.HelmChart {
            name = "kueue"
            oci = "oci://registry.k8s.io/kueue/charts/kueue"
            version = "0.21.0"
            namespace = "kueue-system"
            delivery = "bootstrap"
            values = {managerConfig = {mode = "structured", structuredOverrides = {
                integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset", "trainer.kubeflow.org/trainjob", "ray.io/rayjob", "ray.io/raycluster", "pod", "deployment"]}
                waitForPodsReady = {timeout = "10m", blockAdmission = False, requeuingStrategy = {timestamp = "Eviction", backoffLimitCount = 5}}
            }}}
        }
    }
    training = [
        forge.Adopt {kind = "jobset", namespace = "jobset-system", version = "v0.13.1"}
        forge.Install {
            kind = "kubeflow-trainer"
            # It ships CRDs, so it is a bootstrap chart: apply it with `forge env deploy <env> --target kubeflow-trainer`.
            # forge's tested chart (skill deploy/training): brings JobSet 0.13.0 as a subchart
            # (jobset.install); set jobset = {install = False} where JobSet is adopted. No built-in runtimes
            # (their installer is a hook Job): declare a ClusterTrainingRuntime.
            chart = forge.HelmChart {
                name = "kubeflow-trainer"
                oci = "oci://ghcr.io/kubeflow/charts/kubeflow-trainer"
                version = "2.4.0"
                namespace = "kubeflow-system"
                delivery = "bootstrap"
                values = {jobset = {install = False}}
            }
        }
    ]
    # Dismiss a finding until a date:
    # decisions = [forge.RecommendationDecision {id = "<finding id>", reason = "<why>", expires = "YYYY-MM-DD"}]
}]
# END forge ml discover proposal

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "forge-ml"}
_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", runtime = forge.OnCluster {target = _gpu}}]
    ml_stacks = ml_stacks
})

_chart = lambda n: str -> any { [h for h in _out.helm_charts if h.name == n][0] }
assert_charts = sorted([h.name for h in _out.helm_charts]) == ["kubeflow-trainer", "kueue"]
assert_kueue_tested = _chart("kueue").version == "0.21.0" and _chart("kueue").namespace == "kueue-system" and _chart("kueue").cluster == "k3d-gpu"
assert_kueue_trainjob_integration = "trainer.kubeflow.org/trainjob" in _chart("kueue").values.managerConfig.structuredOverrides.integrations.frameworks
assert_kueue_pods_ready = _chart("kueue").values.managerConfig.structuredOverrides.waitForPodsReady.timeout == "10m" and "enable" not in _chart("kueue").values.managerConfig.structuredOverrides.waitForPodsReady
assert_trainer_tested = _chart("kubeflow-trainer").version == "2.4.0" and _chart("kubeflow-trainer").namespace == "kubeflow-system"
assert_trainer_jobset_off = _chart("kubeflow-trainer").values == {jobset = {install = False}}
assert_projected = [[c.slot, c.mode, c.kind] for c in _out.ml_stacks[0].components if c.slot in ["queue", "training"]] == [["queue", "install", "kueue"], ["training", "adopt", "jobset"], ["training", "install", "kubeflow-trainer"]]
