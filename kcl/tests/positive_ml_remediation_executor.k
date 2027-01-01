"""
Positive test — a forge.Remediation whose executor has an image renders the
in-cluster executor (docs/proposals/ml-remediation.md §2.1, §4.4): its
Namespace, ServiceAccount, the read-only observe ClusterRole and binding, the
Lease Role, a copy of the policy ConfigMap in its namespace (component
ml-remediation-executor, so the control plane still reads one policy), and a
two-replica Deployment that mounts it, stamps its digest, projects a token
for the control plane and runs non-root on a read-only root. Nothing in
recommend may write anything but Events and the Lease. executor = False,
mode "off", and the default (executor = True, which names no image) render
no executor; the default alone is listed for forge's warning, with the org_id
the control plane's token exchange needs
(negative_ml_remediation_executor_without_org.k refuses an executor without
it).
"""

import crypto
import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml", connected_cluster = "h100"}
_b = forge.ClusterTarget {cluster = "gke_acme_b", namespace = "forge-ml"}
_c = forge.ClusterTarget {cluster = "gke_acme_c", namespace = "forge-ml"}
_d = forge.ClusterTarget {cluster = "gke_acme_d", namespace = "forge-ml"}
_img = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "a" * 64

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    control_plane = forge.ControlPlane {endpoint = "https://cp.example.com"}
    ml_stacks = [
        forge.MLStack {cluster = _gpu, remediation = forge.Remediation {executor = forge.RemediationExecutor {image = _img, org_id = "org_acme"}}}
        forge.MLStack {cluster = _b, remediation = forge.Remediation {executor = False}}
        forge.MLStack {cluster = _c, remediation = forge.Remediation {mode = "off", executor = forge.RemediationExecutor {image = _img}}}
        forge.MLStack {cluster = _d, remediation = forge.Remediation {}}
    ]
})

_on = lambda ctx: str -> [any] {
    [m for m in _out.manifests if m.metadata.labels and m.metadata.labels["forge.dev/component"] == "ml-remediation-executor" and m.metadata.labels["forge.dev/cluster"] == ctx]
}
_k = lambda kind: str -> any {
    [m for m in _on("gke_acme_h100") if m.kind == kind][0]
}
_dep = _k("Deployment")
_pod = _dep.spec.template.spec
_c0 = _pod.containers[0]
_cm = _k("ConfigMap")
_env = {e.name: e.value for e in _c0.env if e.value != Undefined}

assert_kinds = sorted([m.kind for m in _on("gke_acme_h100")]) == ["ClusterRole", "ClusterRoleBinding", "ConfigMap", "Deployment", "Role", "RoleBinding", "ServiceAccount"]
assert_names = _k("ServiceAccount").metadata.name == "forge-ml-remediator" and _k("ClusterRole").metadata.name == "forge-ml-remediation-observe" and _dep.metadata.namespace == "forge-ml-remediation"
assert_namespace = len([m for m in _out.manifests if m.kind == "Namespace" and m.metadata.name == "forge-ml-remediation" and m.metadata.labels["forge.dev/cluster"] == "gke_acme_h100"]) == 1
# Events are read back only in the executor's own namespace (replay trusts
# no tenant-writable namespace): the cluster-wide role cannot read them.
assert_events_read_only_in_own_namespace = len([r for r in _k("ClusterRole").rules if "events" in r.resources and "create" not in r.verbs]) == 0 and len([r for r in _k("Role").rules if r.resources == ["events"] and r.verbs == ["list"]]) == 1
assert_observe_read_only = len([v for r in _k("ClusterRole").rules for v in r.verbs if v not in ["get", "list", "watch"] and not (v == "create" and r.resources == ["events"])]) == 0
assert_lease_pinned = [r for r in _k("Role").rules if "update" in r.verbs][0].resourceNames == ["forge-ml-remediator"]
assert_no_act = len([m for m in _out.manifests if m.metadata.name == "forge-ml-remediation-act"]) == 0
assert_policy_copy = _cm.metadata.namespace == "forge-ml-remediation" and _cm.data["policy.json"] == [m for m in _out.manifests if m.kind == "ConfigMap" and m.metadata.labels["forge.dev/component"] == "ml-remediation" and m.metadata.labels["forge.dev/cluster"] == "gke_acme_h100"][0].data["policy.json"]
assert_digest = _dep.spec.template.metadata.annotations["forge.dev/ml-remediation-policy-sha256"] == crypto.sha256(_cm.data["policy.json"])
assert_replicas = _dep.spec.replicas == 2 and _c0.image == _img
assert_env = _env["FORGE_CONTROL_PLANE_URL"] == "https://cp.example.com" and _env["FORGE_CLUSTER_ID"] == "h100" and _env["FORGE_ORG_ID"] == "org_acme" and _env["FORGE_ML_REMEDIATION_POLICY"] == "/etc/forge-ml-remediation/policy.json"
assert_token = [v for v in _pod.volumes if v.name == "token"][0].projected.sources[0].serviceAccountToken.audience == "https://cp.example.com"
assert_hardened = _pod.securityContext.runAsNonRoot and _c0.securityContext.readOnlyRootFilesystem and not _c0.securityContext.allowPrivilegeEscalation
assert_opt_out_and_off = len(_on("gke_acme_b")) == 0 and len(_on("gke_acme_c")) == 0
assert_default_renders_none = len(_on("gke_acme_d")) == 0
assert_default_is_listed = [[e.cluster, e.mode, e.needs_org_id] for e in _out.ml_remediation_no_executor] == [["gke_acme_d", "recommend", True]]
