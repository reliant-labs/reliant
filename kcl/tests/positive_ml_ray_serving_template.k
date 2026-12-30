"""
Positive test — the deploy/ray/serving skill's template, with existing
primitives only: a raw RayService (and the ConfigMap holding its Ray Serve
app) in a release-stamped forge.Manifests group, Ray Serve's metrics as that
group's forge.Telemetry on the Ray head, and RayServices declared on the
Kubernetes inventory beside the Ray objects.

WHAT THIS PINS
  * the RayService is stamped with the release (label + annotation), placed
    on the cluster and the group's namespace, its upgrade strategy, Serve
    config and head-pod selector label kept; the release reaches the head's
    OTEL env;
  * the telemetry takes the group's name, cluster and namespace, and scrapes
    the head's port 8080 for ray_serve_*;
  * the RayService inventory object reaches the agent record exactly as the
    skill declares it (the fields and labels control-plane reads).
"""
# kcl-args: release_version="v3.0.0"

import forge
import forge.workloads as fw
import yaml

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml"}
_release = str(option("release_version")) if option("release_version") else "dev"
_ray_image = "rayproject/ray:2.52.0-py311-cpu"

_app_py = """from ray import serve


@serve.deployment(ray_actor_options={"num_cpus": 0.25})
class Answer:
    async def __call__(self, request) -> dict:
        return {"answer": 42}


app = Answer.bind()
"""

_rayservices = forge.InventoryObject {
    group = "ray.io", resource = "rayservices"
    fields = ["spec.upgradeStrategy.type", "status.serviceStatus", "status.numServeEndpoints",
              "status.activeServiceStatus.rayClusterName", "status.activeServiceStatus.applicationStatuses",
              "status.pendingServiceStatus.rayClusterName", "status.pendingServiceStatus.applicationStatuses"]
    labels = ["app.kubernetes.io/version", "forge.dev/workload"]
}
_rayjobs = forge.InventoryObject {group = "ray.io", resource = "rayjobs", fields = ["status.jobStatus"]}

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
        agent = forge.ObservabilityAgent {kubernetes_inventory = forge.KubernetesInventory {objects = [_rayjobs, _rayservices]}}
    }
    workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", runtime = forge.OnCluster {target = _gpu}}]
    manifests = [forge.Manifests {
        name = "answer", cluster = "k3d-gpu", namespace = "ml"
        stamp_release = True
        objects = [
            {apiVersion = "v1", kind = "ConfigMap", metadata = {name = "answer-app"}, data = {"answer.py" = _app_py}}
            {
                apiVersion = "ray.io/v1", kind = "RayService"
                metadata = {name = "answer"}
                spec = {
                    upgradeStrategy = {type = "NewCluster"}
                    serveConfigV2 = yaml.encode({applications = [{name = "answer", import_path = "answer:app", route_prefix = "/"}]})
                    rayClusterConfig = {
                        rayVersion = "2.52.0"
                        headGroupSpec = {rayStartParams = {}, template = {
                            metadata = {labels = {"app.kubernetes.io/instance" = "answer"}}
                            spec = {
                                containers = [{
                                    name = "ray-head", image = _ray_image
                                    resources = {requests = {cpu = "1", memory = "2Gi"}, limits = {cpu = "1", memory = "2Gi"}}
                                    env = [
                                        {name = "PYTHONPATH", value = "/home/ray/serve"}
                                        {name = "OTEL_RESOURCE_ATTRIBUTES", value = "service.version=${_release}"}
                                    ]
                                    volumeMounts = [{name = "app", mountPath = "/home/ray/serve"}]
                                }]
                                volumes = [{name = "app", configMap = {name = "answer-app"}}]
                            }
                        }}
                    }
                }
            }
        ]
        telemetry = [forge.Telemetry {
            selector = {"ray.io/node-type" = "head", "app.kubernetes.io/instance" = "answer"}
            metrics = [forge.MetricsScrape {port = 8080, allow = "ray_serve_.*"}]
        }]
    }]
})

_obj = lambda kind: str -> any { [m for m in _out.manifests if m.kind == kind][0] }
_rs = _obj("RayService")
assert_rayservice_release_stamped = _rs.metadata.labels["app.kubernetes.io/version"] == "v3.0.0" and _rs.metadata.annotations["forge.dev/release"] == "v3.0.0"
assert_rayservice_placed = _rs.metadata.namespace == "ml" and _rs.metadata.labels["forge.dev/cluster"] == "k3d-gpu" and _rs.metadata.labels["forge.dev/workload"] == "answer"
assert_rayservice_upgrade_strategy = _rs.spec.upgradeStrategy.type == "NewCluster"
assert_rayservice_serve_config = yaml.decode(_rs.spec.serveConfigV2) == {"applications": [{"name": "answer", "import_path": "answer:app", "route_prefix": "/"}]}
_head = _rs.spec.rayClusterConfig.headGroupSpec.template
assert_head_selector_label = _head.metadata.labels["app.kubernetes.io/instance"] == "answer"
assert_head_env = [e.value for e in _head.spec.containers[0].env] == ["/home/ray/serve", "service.version=v3.0.0"]
assert_app_beside_it = _obj("ConfigMap").metadata.namespace == "ml" and "answer.py" in _obj("ConfigMap").data

_t = [t for t in _out.telemetry if t.service_name == "answer"][0]
assert_telemetry_group = _t.cluster == "k3d-gpu" and _t.namespaces == ["ml"] and _t.source == "manifests:answer"
assert_telemetry_head = _t.selector == {"ray.io/node-type": "head", "app.kubernetes.io/instance": "answer"}
assert_telemetry_serve_metrics = [[m.port, m.allow] for m in _t.metrics] == [[8080, "ray_serve_.*"]]

_agent = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec
_inv = [o for o in _agent.kubernetesInventory.objects if o.resource == "rayservices"]
assert_inventory_objects = [o.resource for o in _agent.kubernetesInventory.objects] == ["rayjobs", "rayservices"]
_want_fields = ["spec.upgradeStrategy.type", "status.serviceStatus", "status.numServeEndpoints", "status.activeServiceStatus.rayClusterName", "status.activeServiceStatus.applicationStatuses", "status.pendingServiceStatus.rayClusterName", "status.pendingServiceStatus.applicationStatuses"]
assert_inventory_rayservices = len(_inv) == 1 and _inv[0].group == "ray.io" and _inv[0].mode == "watch" and _inv[0].fields == _want_fields and _inv[0].labels == ["app.kubernetes.io/version", "forge.dev/workload"]
