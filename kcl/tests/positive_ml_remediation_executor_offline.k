"""
Positive test — an executor with no control plane runs offline (Events
only), so it renders without org_id: the org is required only for the
control plane's token exchange. Offline, the implied executor
(executor = True) renders once forge's release pins ML_REMEDIATOR_IMAGE.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_b = forge.ClusterTarget {cluster = "gke_acme_b", namespace = "forge-ml"}

_out = forge.render(forge.Bundle {
    project = "acme", env = "dev", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
        executor = forge.RemediationExecutor {image = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "a" * 64}
    }}, forge.MLStack {cluster = _b, remediation = forge.Remediation {}}]
})

_deps = lambda ctx: str -> [any] {
    [m for m in _out.manifests if m.kind == "Deployment" and m.metadata.name == "forge-ml-remediator" and m.metadata.labels["forge.dev/cluster"] == ctx]
}
_dep = _deps("gke_acme_h100")
_env = {e.name: e.value for e in _dep[0].spec.template.spec.containers[0].env if e.value != Undefined}

assert_renders_offline = len(_dep) == 1 and _env["FORGE_CONTROL_PLANE_URL"] == "" and _env["FORGE_ORG_ID"] == ""
assert_implied_renders_once_pinned = (len(_deps("gke_acme_b")) == 1) == (forge.ML_REMEDIATOR_IMAGE != "")
