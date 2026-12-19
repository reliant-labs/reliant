"""
Positive test — an executor with credential = "key" (decision R3 (b) of
docs/proposals/ml-remediation.md) authenticates with a key the control plane
delivers: forge lists the Secret forge-ml-remediator-key in the executor's
namespace as a derived forge.ControlPlaneSecret of kind ml_remediate_key
(key "token", on the stack's connected cluster), which is what the control
plane delivers and connect's delivery grant names; the Deployment already
mounts it as an optional Secret and tells the executor to use it alone. The
default, "federated", lists no Secret.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml", connected_cluster = "h100"}
_fed = forge.ClusterTarget {cluster = "gke_acme_fed", namespace = "forge-ml", connected_cluster = "fed"}
_img = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "a" * 64

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    control_plane = forge.ControlPlane {endpoint = "https://cp.example.com"}
    ml_stacks = [
        forge.MLStack {cluster = _gpu, remediation = forge.Remediation {executor = forge.RemediationExecutor {image = _img, org_id = "org-acme", credential = "key"}}}
        forge.MLStack {cluster = _fed, remediation = forge.Remediation {executor = forge.RemediationExecutor {image = _img, org_id = "org-acme"}}}
    ]
})

_cps = [s for s in _out.control_plane_secrets if s.kind == "ml_remediate_key"]
_dep = lambda ctx: str -> any {
    [m for m in _out.manifests if m.kind == "Deployment" and m.metadata.labels and m.metadata.labels["forge.dev/component"] == "ml-remediation-executor" and m.metadata.labels["forge.dev/cluster"] == ctx][0]
}
_env = lambda ctx: str -> {str:str} {
    {e.name: e.value for e in _dep(ctx).spec.template.spec.containers[0].env if e.value != Undefined}
}
_key_vol = [v for v in _dep("gke_acme_h100").spec.template.spec.volumes if v.name == "key"][0]

assert_one_key = len(_cps) == 1
assert_key_secret = _cps[0].name == "forge-ml-remediator-key" and _cps[0].namespace == "forge-ml-remediation" and _cps[0].cluster == "gke_acme_h100" and _cps[0].connected_cluster == "h100" and _cps[0].keys == ["token"]
assert_mounted = _key_vol.secret.secretName == "forge-ml-remediator-key" and _key_vol.secret.optional
assert_key_only = _env("gke_acme_h100")["FORGE_ML_REMEDIATOR_CREDENTIAL"] == "key" and _env("gke_acme_fed")["FORGE_ML_REMEDIATOR_CREDENTIAL"] == "federated"
