"""
Positive test — the stack `forge ml discover` proposes for a cluster whose
RayJobs and RayClusters no KubeRay operator runs, with the
ray-operator-missing finding's install applied, renders through forge's KCL
module.

The stack between the markers is Propose's output, held to it by
internal/mlrecs TestRayProposalFixture (`go test ./internal/mlrecs -run
TestRayProposalFixture -update` rewrites it).

WHAT THIS PINS
  * KubeRay is adopt-only by policy, and the proposed Install carries the
    reason the KCL requires, naming the finding;
  * it lowers to a bootstrap helm_chart on the stack's cluster at forge's
    tested version and namespace (internal/mldiscover TestedCharts), from the
    chart repository (KubeRay publishes no OCI chart), webhooks off.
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
# END forge ml discover proposal

_gpu = forge.ClusterTarget {cluster = "k3d-gpu", namespace = "forge-ml"}
_out = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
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
