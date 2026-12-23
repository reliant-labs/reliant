"""Only an emitted agent adds an ML cluster to apply targets: a cluster a
forge.NodeAgent targets while observability is off or there is no destination
gets none; nor does a stack's cluster that a telemetry entry scrapes with no
NodeAgent (v1.13.0's shape), with or without the env's own collector."""
# kcl-args: mode=external policy=local | mode=external policy=flux
# kcl-args: mode=disabled policy=local | mode=disabled policy=flux
# kcl-args: mode=no-destination policy=local | mode=no-destination policy=flux
# kcl-args: mode=no-node-agent policy=local | mode=no-node-agent policy=flux
import forge

_mode = option("mode", default="external")
_policy = option("policy", default="local")
_outs = [forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    lifecycle = "local" if _policy == "local" else Undefined
    applier = "flux" if _policy == "flux" else Undefined
    cluster_target = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
    observability = forge.Observability {
        enabled = _mode != "disabled"
        node_agents = [forge.NodeAgent {target = forge.ClusterTarget {cluster = "gke_acme_us-central1_gpu", namespace = "forge-ml"}}] if _mode in ["disabled", "no-destination"] else []
        destination = forge.ObservabilityDestination {endpoint = "https://otlp.example.com"} if _mode != "no-destination" else Undefined
        telemetry_collector = forge.TelemetryCollector {namespace = "otel", pod_labels = {app = "otel"}} if _mode == "external" else Undefined
        telemetry = [forge.Telemetry {
            service_name = "prometheus", scope = "platform", cluster = "gke_acme_us-central1_gpu"
            namespaces = ["monitoring"], selector = {app = "prometheus"}
            metrics = [forge.MetricsScrape {port = 9090}]
        }] if _mode != "disabled" else []
    }
    ml_stacks = [forge.MLStack {
        cluster = forge.ClusterTarget {cluster = "gke_acme_us-central1_gpu", namespace = "forge-ml"}
        monitoring = [forge.Adopt {kind = "prometheus", namespace = "monitoring"}]
    }]
})]
assert_no_remote_agent = all out in _outs {len([m for m in out.manifests if m.kind == "ObservabilityAgent" and m.metadata.labels["forge.dev/cluster"] == "gke_acme_us-central1_gpu"]) == 0}
