"""
Positive test — the stack `forge ml discover` proposes for a cluster that
runs GPU Jobs and JobSet but no queue, with the gpu-jobs-bypass-queue
finding's installs applied, renders through forge's KCL module.

The proposal between the markers is Propose's output from its stack on (the
stack, its scrapes and its inventory objects), held to it by
internal/mlrecs TestTrainingProposalFixture (`go test ./internal/mlrecs -run
TestTrainingProposalFixture -update` rewrites it).

WHAT THIS PINS
  * Kueue and Kubeflow Trainer lower to bootstrap helm_charts on the stack's
    cluster at forge's tested versions and namespaces (internal/mldiscover
    TestedCharts), Kueue with its TrainJob integration and waitForPodsReady;
  * Trainer's bundled JobSet is off (jobset.install = False) because JobSet
    already runs, and is adopted, not installed;
  * wired into the env's observability as the proposal's header says, the
    training objects of the adopted JobSet and both installs (internal/
    mldiscover TestedInventory) reach the node agent's Kubernetes inventory,
    each resource once.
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

# The scrapes of the components above: forge.Adopt and forge.Install only
# declare what runs, and the collector scrapes what this env's observability
# lists. Add them to its main.k (beside any telemetry it already lists):
#
#     forge.Bundle {
#         observability = forge.Observability {telemetry = ml.ml_telemetry}
#     }
ml_telemetry = [
    forge.Telemetry {
        service_name = "dcgm-exporter", scope = "platform", cluster = "k3d-gpu"
        namespaces = ["gpu-operator"], selector = {"app": "nvidia-dcgm-exporter"}
        # The fields discovery found it exporting (version-default: dcgm-exporter 4.4.1-4.6.0 etc/default-counters.csv (default of 4.4.1-4.6.0-ubuntu22.04)).
        metrics = [forge.MetricsScrape {port = 9400, allow = "DCGM_FI_DEV_CORRECTABLE_REMAPPED_ROWS|DCGM_FI_DEV_DEC_UTIL|DCGM_FI_DEV_ENC_UTIL|DCGM_FI_DEV_FB_FREE|DCGM_FI_DEV_FB_RESERVED|DCGM_FI_DEV_FB_USED|DCGM_FI_DEV_GPU_TEMP|DCGM_FI_DEV_GPU_UTIL|DCGM_FI_DEV_MEMORY_TEMP|DCGM_FI_DEV_MEM_CLOCK|DCGM_FI_DEV_MEM_COPY_UTIL|DCGM_FI_DEV_NVLINK_BANDWIDTH_TOTAL|DCGM_FI_DEV_PCIE_REPLAY_COUNTER|DCGM_FI_DEV_POWER_USAGE|DCGM_FI_DEV_ROW_REMAP_FAILURE|DCGM_FI_DEV_SM_CLOCK|DCGM_FI_DEV_TOTAL_ENERGY_CONSUMPTION|DCGM_FI_DEV_UNCORRECTABLE_REMAPPED_ROWS|DCGM_FI_DEV_VGPU_LICENSE_STATUS|DCGM_FI_DEV_XID_ERRORS|DCGM_FI_DRIVER_VERSION|DCGM_FI_PROF_DRAM_ACTIVE|DCGM_FI_PROF_GR_ENGINE_ACTIVE|DCGM_FI_PROF_PCIE_RX_BYTES|DCGM_FI_PROF_PCIE_TX_BYTES|DCGM_FI_PROF_PIPE_TENSOR_ACTIVE"}]
    }
]

# What Reliant reads of the add-ons above: their objects on the cluster's
# Kubernetes inventory (skills deploy/training, deploy/ray). The collector
# stops on a CRD the API server does not serve, so declare them for this
# cluster alone. In this env's main.k, where it is the env's one cluster:
#
#     forge.Bundle {
#         observability = forge.Observability {agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = ml.ml_inventory_objects}}}
#     }
#
# else in its forge.Observability, on this cluster's agent:
#
#     node_agents = [forge.NodeAgent {target = <the stack's forge.ClusterTarget>, kubernetes_inventory = forge.KubernetesInventory {objects = ml.ml_inventory_objects}}]
#
# beside any objects the inventory already declares (one entry per resource).
ml_inventory_objects = [
    # kueue
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "workloads"
        fields = ["spec.queueName", "spec.priority", "spec.priorityClassName", "spec.active",
                  "status.admission.clusterQueue", "status.requeueState.count"]
        labels = ["kueue.x-k8s.io/queue-name"]
        lists = [
            forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
            forge.InventoryList {path = "spec.podSets", fields = ["name", "count"]}
            forge.InventoryList {path = "status.admission.podSetAssignments", fields = ["name", "count", "flavors",
                "resourceUsage"]}
            forge.InventoryList {path = "status.schedulingStats.evictions", fields = ["reason", "underlyingCause", "count"]}
            forge.InventoryList {path = "status.resourceRequests", fields = ["name", "resources"]}
        ]
    }
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "clusterqueues"
        fields = ["spec.cohort", "spec.cohortName", "spec.queueingStrategy", "spec.stopPolicy",
                  "spec.preemption.withinClusterQueue", "spec.preemption.reclaimWithinCohort", "status.pendingWorkloads",
                  "status.admittedWorkloads"]
        lists = [
            forge.InventoryList {path = "spec.resourceGroups", max = 2, lists = [
                forge.InventoryList {path = "flavors", fields = ["name"], max = 4, lists = [
                    forge.InventoryList {path = "resources", fields = ["name", "nominalQuota", "borrowingLimit",
                        "lendingLimit"], max = 4}
                ]}
            ]}
            forge.InventoryList {path = "status.flavorsUsage", fields = ["name"], lists = [
                forge.InventoryList {path = "resources", fields = ["name", "total", "borrowed"], max = 4}
            ]}
        ]
    }
    forge.InventoryObject {
        group = "kueue.x-k8s.io", resource = "localqueues"
        fields = ["spec.clusterQueue"]
    }
    # jobset
    forge.InventoryObject {
        group = "jobset.x-k8s.io", resource = "jobsets"
        fields = ["spec.failurePolicy.maxRestarts", "spec.suspend", "status.restarts", "status.restartsCountTowardsMax",
                  "status.terminalState"]
        lists = [
            forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
            forge.InventoryList {path = "status.replicatedJobsStatus", fields = ["name", "ready", "succeeded", "failed",
                "active", "suspended"]}
        ]
    }
    forge.InventoryObject {
        group = "batch", resource = "jobs"
        label_selector = "jobset.sigs.k8s.io/jobset-name"
        fields = ["status.startTime", "status.completionTime", "status.active", "status.failed", "status.succeeded",
                  "status.ready"]
        labels = ["jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-uid", "jobset.sigs.k8s.io/restart-attempt",
                  "jobset.sigs.k8s.io/replicatedjob-name", "jobset.sigs.k8s.io/job-index"]
        lists = [
            forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
        ]
    }
    forge.InventoryObject {
        resource = "pods"
        label_selector = "jobset.sigs.k8s.io/jobset-name"
        fields = ["spec.nodeName", "status.phase", "status.reason", "status.startTime"]
        labels = ["jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-uid", "jobset.sigs.k8s.io/restart-attempt",
                  "jobset.sigs.k8s.io/replicatedjob-name", "jobset.sigs.k8s.io/job-index",
                  "batch.kubernetes.io/job-completion-index"]
        lists = [
            forge.InventoryList {path = "spec.containers", fields = ["name", "image", "resources.requests",
                "resources.limits"]}
            forge.InventoryList {path = "status.containerStatuses", fields = ["name", "restartCount", "ready", "imageID",
                "state.running.startedAt", "state.terminated.reason", "state.terminated.exitCode",
                "state.terminated.startedAt", "state.terminated.finishedAt", "lastState.terminated.reason",
                "lastState.terminated.exitCode", "lastState.terminated.finishedAt"]}
        ]
    }
    # kubeflow-trainer
    forge.InventoryObject {
        group = "trainer.kubeflow.org", resource = "trainjobs"
        fields = ["spec.runtimeRef.name", "spec.runtimeRef.kind", "spec.trainer.numNodes", "spec.trainer.numProcPerNode",
                  "spec.trainer.image", "spec.suspend"]
        lists = [
            forge.InventoryList {path = "status.jobsStatus", fields = ["name", "ready", "succeeded", "failed", "active",
                "suspended"]}
        ]
    }
]
# END forge ml discover proposal

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "forge-ml"}
_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
        telemetry = ml_telemetry
        agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = ml_inventory_objects}}
    }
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

_agent = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec
assert_inventory_objects = [o.resource for o in _agent.kubernetesInventory.objects] == ["workloads", "clusterqueues", "localqueues", "jobsets", "jobs", "pods", "trainjobs"]
assert_inventory_jobset_selected = [o.labelSelector for o in _agent.kubernetesInventory.objects if o.resource in ["jobs", "pods"]] == ["jobset.sigs.k8s.io/jobset-name", "jobset.sigs.k8s.io/jobset-name"]
