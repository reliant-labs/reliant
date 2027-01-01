"""
Positive test — the deploy/ray skill's "Metrics": two forge.Telemetry, the
KubeRay operator's scrape and Ray's own from every Ray node, in an env with a
node agent on the Ray cluster.

WHAT THIS PINS
  * both reach the node agent on the Ray cluster, platform-scoped;
  * Ray's selects every Ray node (head and workers) by KubeRay's
    ray.io/is-ray-node label, on the metrics export port KubeRay gives every
    Ray container (8080), allowing ray_* with a sample limit a busy cluster
    fits in;
  * the operator's keeps its port and allow list.
"""

import forge
import forge.workloads as fw

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "ml"}

_telemetry = [
    forge.Telemetry {
        service_name = "kuberay", scope = "platform", cluster = "k3d-gpu"
        namespaces = ["kuberay-system"], selector = {"app.kubernetes.io/name" = "kuberay-operator"}
        metrics = [forge.MetricsScrape {port = 8080, allow = "kuberay_.*"}]
    }
    forge.Telemetry {
        service_name = "ray", scope = "platform", cluster = "k3d-gpu"
        namespaces = ["ml"], selector = {"ray.io/is-ray-node" = "yes"}   # head and workers
        metrics = [forge.MetricsScrape {port = 8080, allow = "ray_.*", sample_limit = 20000}]
    }
]

_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = _gpu
    observability = forge.Observability {
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"}
        telemetry = _telemetry
    }
    workloads = [fw.Workload {name = "api", image = "registry.example.com/acme/api:1", runtime = forge.OnCluster {target = _gpu}}]
})

_agent = [m for m in _out.manifests if m.kind == "ObservabilityAgent"][0].spec
_target = lambda svc: str -> any { [t for t in _agent.telemetry if t.service_name == svc][0] }
assert_both_on_the_agent = sorted([t.service_name for t in _agent.telemetry]) == ["kuberay", "ray"]
assert_platform_scoped = _target("ray").scope == "platform" and _target("kuberay").scope == "platform"
assert_every_ray_node = _target("ray").selector == {"ray.io/is-ray-node": "yes"} and _target("ray").namespaces == ["ml"]
assert_ray_scrape = _target("ray").metrics[0].port == 8080 and _target("ray").metrics[0].allow == "ray_.*" and _target("ray").metrics[0].sample_limit == 20000
assert_operator_scrape = _target("kuberay").metrics[0].port == 8080 and _target("kuberay").metrics[0].allow == "kuberay_.*"
