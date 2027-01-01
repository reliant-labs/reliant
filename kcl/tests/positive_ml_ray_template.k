"""
Positive test — the deploy/ray skill's template, with existing primitives
only: KubeRay (an Install of forge's tested chart, with the reason an
adopt-only kind needs) and Kueue as forge.Install of their tested charts
(internal/mldiscover TestedCharts) in an MLStack; queues as forge.Manifests;
the work as a raw RayJob in a release-stamped forge.Manifests group; the
operator's metrics as a forge.Telemetry; RayJobs and RayClusters declared on
the Kubernetes inventory.

WHAT THIS PINS
  * both Installs lower to bootstrap helm_charts on the stack's cluster:
    KubeRay from its chart repository (no OCI chart), webhooks off, its
    reason projected; Kueue with its RayJob and RayCluster integrations;
  * the RayJob is stamped with the release (label + annotation), placed on
    the cluster and the group's namespace, its queue label and Kueue's
    requirements (shutdownAfterJobFinishes, fixed worker group) kept;
  * the head and every worker container carry reliant_forge.train.ray's env
    (FORGE_RAY_CLUSTER from KubeRay's ray.io/cluster label, K8S_NAMESPACE)
    and the cluster collector's OTLP endpoint;
  * the Ray objects reach the agent record's inventory, and the operator's
    scrape the telemetry.
"""
# kcl-args: release_version="v3.0.0"

import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml"}
_release = str(option("release_version")) if option("release_version") else "dev"
_ray_image = "rayproject/ray:2.52.0-py311-cpu"

_owners = forge.InventoryList {path = "metadata.ownerReferences", fields = ["apiVersion", "kind", "name", "uid"], max = 4}
_ray_objects = [
    forge.InventoryObject {
        group = "ray.io", resource = "rayjobs"
        fields = ["spec.suspend", "spec.backoffLimit", "spec.shutdownAfterJobFinishes", "spec.submissionMode",
                  "status.jobStatus", "status.jobDeploymentStatus", "status.reason", "status.rayClusterName", "status.jobId",
                  "status.startTime", "status.endTime", "status.failed", "status.succeeded"]
        labels = ["kueue.x-k8s.io/queue-name"]
    }
    forge.InventoryObject {
        group = "ray.io", resource = "rayclusters"
        fields = ["spec.rayVersion", "spec.suspend", "status.reason",
                  "status.desiredWorkerReplicas", "status.readyWorkerReplicas", "status.availableWorkerReplicas",
                  "status.desiredCPU", "status.desiredGPU", "status.desiredMemory"]
        labels = ["kueue.x-k8s.io/queue-name", "ray.io/originated-from-crd"]
        lists = [_owners, forge.InventoryList {path = "spec.workerGroupSpecs", fields = ["groupName", "replicas", "minReplicas", "maxReplicas"], max = 4}]
    }
]
_telemetry = [forge.Telemetry {
    service_name = "kuberay", scope = "platform", cluster = "k3d-gpu"
    namespaces = ["kuberay-system"], selector = {"app.kubernetes.io/name" = "kuberay-operator"}
    metrics = [forge.MetricsScrape {port = 8080, allow = "kuberay_.*"}]
}]
_obs = forge.Observability {
    destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
    telemetry = _telemetry
    agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = _ray_objects}}
}

_ray_node = lambda name: str, requests: {str:str} -> any {
    {spec = {containers = [{
        name = name, image = _ray_image, resources = {requests = requests, limits = requests}
        env = [
            {name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.version=${_release}"}
            {name = "FORGE_RAY_CLUSTER", valueFrom = {fieldRef = {fieldPath = "metadata.labels['ray.io/cluster']"}}}
            {name = "K8S_NAMESPACE", valueFrom = {fieldRef = {fieldPath = "metadata.namespace"}}}
            {name = "OTEL_EXPORTER_OTLP_ENDPOINT", value = forge.otlp_value("endpoint", _obs, "k3d-gpu")}
            {name = "OTEL_EXPORTER_OTLP_PROTOCOL", value = "http/protobuf"}
        ]
    }]}}
}

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    observability = _obs
    workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", runtime = forge.OnCluster {target = _gpu}}]
    ml_stacks = [forge.MLStack {
        cluster = _gpu
        queue = forge.Install {
            kind = "kueue"
            chart = forge.HelmChart {
                name = "kueue", oci = "oci://registry.k8s.io/kueue/charts/kueue", version = "0.21.0", namespace = "kueue-system"
                values = {managerConfig = {mode = "structured", structuredOverrides = {
                    integrations = {frameworks = ["batch/job", "jobset.x-k8s.io/jobset", "trainer.kubeflow.org/trainjob", "ray.io/rayjob", "ray.io/raycluster", "pod", "deployment"]}
                    waitForPodsReady = {timeout = "10m", blockAdmission = False, requeuingStrategy = {timestamp = "Eviction", backoffLimitCount = 5}}
                }}}
            }
        }
        training = [forge.Install {
            kind = "kuberay"
            reason = "the research team's RayJobs need a KubeRay operator and this cluster runs none"
            chart = forge.HelmChart {
                name = "kuberay-operator", repo = "https://ray-project.github.io/kuberay-helm/", chart = "kuberay-operator", version = "1.8.0", namespace = "kuberay-system"
                values = {webhooks = {enabled = False}, metrics = {enabled = True, serviceMonitor = {enabled = False}}}
            }
        }]
    }]
    manifests = [
        forge.Manifests {
            name = "ray-queues", cluster = "k3d-gpu", namespace = "ml"
            objects = [
                {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "ResourceFlavor", metadata = {name = "default"}}
                {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "ClusterQueue", metadata = {name = "ray"}, spec = {
                    namespaceSelector = {}
                    resourceGroups = [{coveredResources = ["cpu", "memory", "nvidia.com/gpu"], flavors = [{name = "default", resources = [
                        {name = "cpu", nominalQuota = "16"}, {name = "memory", nominalQuota = "64Gi"}, {name = "nvidia.com/gpu", nominalQuota = "4"}]}]}]
                }}
                {apiVersion = "kueue.x-k8s.io/v1beta2", kind = "LocalQueue", metadata = {name = "team-ray"}, spec = {clusterQueue = "ray"}}
            ]
        }
        forge.Manifests {
            name = "ray-batch", cluster = "k3d-gpu", namespace = "ml"
            stamp_release = True
            objects = [{
                apiVersion = "ray.io/v1", kind = "RayJob"
                metadata = {name = "embed-corpus", labels = {"kueue.x-k8s.io/queue-name" = "team-ray"}}
                spec = {
                    entrypoint = "python -c 'import ray; ray.init(); print(ray.cluster_resources())'"
                    shutdownAfterJobFinishes = True
                    ttlSecondsAfterFinished = 300
                    backoffLimit = 1
                    rayClusterSpec = {
                        rayVersion = "2.52.0"
                        headGroupSpec = {rayStartParams = {}, template = _ray_node("ray-head", {cpu = "1", memory = "2Gi"})}
                        workerGroupSpecs = [{
                            groupName = "cpu", replicas = 2, minReplicas = 2, maxReplicas = 2, rayStartParams = {}
                            template = _ray_node("ray-worker", {cpu = "1", memory = "2Gi"})
                        }]
                    }
                }
            }]
        }
    ]
})

_chart = lambda n: str -> any { [h for h in _out.helm_charts if h.name == n][0] }
assert_kuberay_pinned = _chart("kuberay-operator").repo == "https://ray-project.github.io/kuberay-helm/" and _chart("kuberay-operator").chart == "kuberay-operator" and _chart("kuberay-operator").version == "1.8.0" and _chart("kuberay-operator").namespace == "kuberay-system" and _chart("kuberay-operator").cluster == "k3d-gpu"
assert_kuberay_webhooks_off = _chart("kuberay-operator").values.webhooks.enabled == False and _chart("kuberay-operator").values.metrics.serviceMonitor.enabled == False
assert_kuberay_reason_projected = [c.reason for c in _out.ml_stacks[0].components if c.kind == "kuberay"] == ["the research team's RayJobs need a KubeRay operator and this cluster runs none"]
assert_kueue_ray_integrations = "ray.io/rayjob" in _chart("kueue").values.managerConfig.structuredOverrides.integrations.frameworks and "ray.io/raycluster" in _chart("kueue").values.managerConfig.structuredOverrides.integrations.frameworks

_obj = lambda kind: str -> any { [m for m in _out.manifests if m.kind == kind][0] }
_rj = _obj("RayJob")
assert_rayjob_release_stamped = _rj.metadata.labels["app.kubernetes.io/version"] == "v3.0.0" and _rj.metadata.annotations["forge.dev/release"] == "v3.0.0"
assert_rayjob_placed = _rj.metadata.namespace == "ml" and _rj.metadata.labels["forge.dev/cluster"] == "k3d-gpu" and _rj.metadata.labels["forge.dev/workload"] == "ray-batch"
assert_rayjob_queued = _rj.metadata.labels["kueue.x-k8s.io/queue-name"] == "team-ray" and _rj.spec.shutdownAfterJobFinishes == True
assert_rayjob_fixed_workers = [[g.replicas, g.minReplicas, g.maxReplicas] for g in _rj.spec.rayClusterSpec.workerGroupSpecs] == [[2, 2, 2]]
assert_rayjob_env = _rj.spec.rayClusterSpec.headGroupSpec.template.spec.containers[0].env[0].value == "service.version=v3.0.0"
# reliant_forge.train.ray's identity and export on the head AND every worker.
_node_envs = [_rj.spec.rayClusterSpec.headGroupSpec.template.spec.containers[0].env] + [g.template.spec.containers[0].env for g in _rj.spec.rayClusterSpec.workerGroupSpecs]
_env_of = lambda env: [any], n: str -> any { [e for e in env if e.name == n][0] }
assert_ray_cluster_env = all env in _node_envs { _env_of(env, "FORGE_RAY_CLUSTER").valueFrom.fieldRef.fieldPath == "metadata.labels['ray.io/cluster']" }
assert_ray_namespace_env = all env in _node_envs { _env_of(env, "K8S_NAMESPACE").valueFrom.fieldRef.fieldPath == "metadata.namespace" }
assert_ray_otlp_env = all env in _node_envs { _env_of(env, "OTEL_EXPORTER_OTLP_ENDPOINT").value == "http://otel-agent.forge-observability.svc.cluster.local:4318" and _env_of(env, "OTEL_EXPORTER_OTLP_PROTOCOL").value == "http/protobuf" }
assert_ray_node_count = len(_node_envs) == 2
assert_queues_scoped = "namespace" not in _obj("ClusterQueue").metadata and _obj("LocalQueue").metadata.namespace == "ml"

_agent = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec
assert_inventory_objects = [o.resource for o in _agent.kubernetesInventory.objects] == ["rayjobs", "rayclusters"]
assert_inventory_worker_groups = _agent.kubernetesInventory.objects[1].lists[1].path == "spec.workerGroupSpecs"
