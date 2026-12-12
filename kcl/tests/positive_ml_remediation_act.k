"""
Positive test — mode "act" (slice 4) renders, beside recommend's objects,
the act ClusterRole (patch nodes only) and its binding, a Role and binding in
each declared training namespace (delete pods, patch jobsets; create, patch
and delete configmaps, for a rewind; no eviction: the admission policy cannot
check one) and the ValidatingAdmissionPolicy forge-ml-remediation with its
binding: matched on the executor's exact ServiceAccount username, failing
closed, denying. Recommend renders none of them. Later slices stay refused
in act too.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_rec = forge.ClusterTarget {cluster = "gke_acme_rec", namespace = "forge-ml"}
_img = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "b" * 64

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [
        forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
            mode = "act", namespaces = ["research", "prod-train"]
            rules = [forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}
                     forge.RemediationRule {on = "node_lost", do = ["replace", "resume"], approve = True}]
            executor = forge.RemediationExecutor {image = _img}
        }}
        forge.MLStack {cluster = _rec, remediation = forge.Remediation {executor = forge.RemediationExecutor {image = _img}}}
    ]
})

_on = lambda ctx: str -> [any] {
    [m for m in _out.manifests if m.metadata.labels and m.metadata.labels["forge.dev/component"] == "ml-remediation-executor" and m.metadata.labels["forge.dev/cluster"] == ctx]
}
_act = [m for m in _on("gke_acme_h100") if m.metadata.name in ["forge-ml-remediation-act", "forge-ml-remediation"] and m.kind != "ConfigMap"]
_cr = [m for m in _act if m.kind == "ClusterRole"][0]
_roles = [m for m in _act if m.kind == "Role"]
_vap = [m for m in _act if m.kind == "ValidatingAdmissionPolicy"][0]
_vapb = [m for m in _act if m.kind == "ValidatingAdmissionPolicyBinding"][0]

assert_act_kinds = sorted([m.kind for m in _act]) == ["ClusterRole", "ClusterRoleBinding", "Role", "Role", "RoleBinding", "RoleBinding", "ValidatingAdmissionPolicy", "ValidatingAdmissionPolicyBinding"]
assert_cluster_role_patch_nodes_only = _cr.rules == [{apiGroups = [""], resources = ["nodes"], verbs = ["patch"]}]
assert_role_per_namespace = sorted([r.metadata.namespace for r in _roles]) == ["prod-train", "research"]
assert_role_rules = [[v for rule in _roles[0].rules for v in rule.verbs]] == [["delete", "patch", "create", "patch", "delete"]] and _roles[0].rules[1].resources == ["jobsets"] and _roles[0].rules[2].resources == ["configmaps"]
assert_no_eviction_grant = len([r for r in _roles for rule in r.rules if "pods/eviction" in rule.resources]) == 0
assert_vap_matches_the_sa = _vap.spec.matchConditions[0].expression == "request.userInfo.username == 'system:serviceaccount:forge-ml-remediation:forge-ml-remediator'"
assert_vap_fail_closed = _vap.spec.failurePolicy == "Fail" and _vapb.spec.validationActions == ["Deny"] and _vapb.spec.policyName == "forge-ml-remediation"
assert_vap_names_namespaces = len([v for v in _vap.spec.validations if "['research', 'prod-train']" in v.expression]) == 3
assert_recommend_has_no_act = len([m for m in _on("gke_acme_rec") if m.metadata.name in ["forge-ml-remediation-act"] or m.kind.startswith("ValidatingAdmission")]) == 0
assert_policy_mode = [p.mode for p in _out.ml_remediation] == ["act", "recommend"]
