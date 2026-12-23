"""
Positive test — the stack `forge ml discover` proposes for a cluster whose
RayJobs and RayClusters no KubeRay operator runs, with the
ray-operator-missing finding's install applied, renders through forge's KCL
module.

The proposal between the markers is Propose's output from its stack on (the
stack, its scrapes and its inventory objects), held to it by
internal/mlrecs TestRayProposalFixture (`go test ./internal/mlrecs -run
TestRayProposalFixture -update` rewrites it).

WHAT THIS PINS
  * KubeRay is adopt-only by policy, and the proposed Install carries the
    reason the KCL requires, naming the finding;
  * it lowers to a bootstrap helm_chart on the stack's cluster at forge's
    tested version and namespace (internal/mldiscover TestedCharts), from the
    chart repository (KubeRay publishes no OCI chart), webhooks off;
  * wired into the env's observability as the proposal's header says, the
    operator's scrape reaches the node agent's telemetry and the RayJobs and
    RayClusters (internal/mldiscover TestedInventory) its Kubernetes
    inventory.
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
    training = [
        forge.Install {
            kind = "kuberay"
            # kuberay is adopt-only by policy: the KCL refuses this Install without a reason.
            reason = "Ray objects exist on this cluster and no KubeRay operator reconciles them (finding ray-operator-missing)"
            # It ships CRDs, so it is a bootstrap chart: apply it with `forge env deploy <env> --target kuberay-operator`.
            # forge's tested chart (skill deploy/ray): webhooks off (they would need cert-manager); operator
            # metrics on :8080 with no ServiceMonitor (forge scrapes it through a forge.Telemetry).
            chart = forge.HelmChart {
                name = "kuberay-operator"
                repo = "https://ray-project.github.io/kuberay-helm/"
                chart = "kuberay-operator"
                version = "1.8.0"
                namespace = "kuberay-system"
                delivery = "bootstrap"
                values = {webhooks = {enabled = False}, metrics = {enabled = True, serviceMonitor = {enabled = False}}}
            }
        }
    ]
    # CRDs with no controller, not adopted: kuberay.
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
    forge.Telemetry {
        service_name = "kuberay", scope = "platform", cluster = "k3d-gpu"
        namespaces = ["kuberay-system"], selector = {"app.kubernetes.io/name": "kuberay-operator"}
        metrics = [forge.MetricsScrape {port = 8080, allow = "kuberay_.*"}]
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
    # kuberay
    forge.InventoryObject {
        group = "ray.io", resource = "rayjobs"
        fields = ["spec.suspend", "spec.backoffLimit", "spec.shutdownAfterJobFinishes", "spec.submissionMode",
                  "status.jobStatus", "status.jobDeploymentStatus", "status.reason", "status.rayClusterName",
                  "status.jobId", "status.startTime", "status.endTime", "status.failed", "status.succeeded"]
        labels = ["kueue.x-k8s.io/queue-name"]
    }
    forge.InventoryObject {
        group = "ray.io", resource = "rayclusters"
        fields = ["spec.rayVersion", "spec.suspend", "status.reason", "status.desiredWorkerReplicas",
                  "status.readyWorkerReplicas", "status.availableWorkerReplicas", "status.desiredCPU", "status.desiredGPU",
                  "status.desiredMemory"]
        labels = ["kueue.x-k8s.io/queue-name", "ray.io/originated-from-crd"]
        lists = [
            forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
            forge.InventoryList {path = "spec.workerGroupSpecs", fields = ["groupName", "replicas", "minReplicas",
                "maxReplicas"], max = 4}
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
assert_charts = [h.name for h in _out.helm_charts] == ["kuberay-operator"]
assert_kuberay_tested = _chart("kuberay-operator").repo == "https://ray-project.github.io/kuberay-helm/" and _chart("kuberay-operator").chart == "kuberay-operator" and _chart("kuberay-operator").version == "1.8.0" and _chart("kuberay-operator").namespace == "kuberay-system" and _chart("kuberay-operator").cluster == "k3d-gpu"
assert_kuberay_webhooks_off = _chart("kuberay-operator").values.webhooks.enabled == False
assert_kuberay_labelled = _chart("kuberay-operator").labels["forge.dev/component"] == "ml-kuberay"
assert_reason_projected = [c.reason for c in _out.ml_stacks[0].components if c.kind == "kuberay"] == ["Ray objects exist on this cluster and no KubeRay operator reconciles them (finding ray-operator-missing)"]
assert_projected = [[c.slot, c.mode, c.kind] for c in _out.ml_stacks[0].components if c.slot == "training"] == [["training", "install", "kuberay"]]

_agent = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec
assert_inventory_objects = [o.resource for o in _agent.kubernetesInventory.objects] == ["rayjobs", "rayclusters"]
assert_inventory_worker_groups = _agent.kubernetesInventory.objects[1].lists[1].path == "spec.workerGroupSpecs" and _agent.kubernetesInventory.objects[1].lists[1].max == 4
_kuberay = [x for x in _agent.telemetry if x.service_name == "kuberay"]
assert_operator_scraped = len(_kuberay) == 1 and _kuberay[0].metrics[0].port == 8080
