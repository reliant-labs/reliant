"""
Positive test — a declared forge.Remediation not mode "off" renders one
ConfigMap, forge-ml-remediation, on the stack's cluster in its namespace,
whose policy.json is exactly the stack's output.ml_remediation entry
(compact JSON). Mode "off" renders none. A namespace the env already
renders gets no second Namespace; one it does not gets one, as for a bundle
Install.
"""

import json
import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_off = forge.ClusterTarget {cluster = "gke_acme_tpu", namespace = "forge-ml"}
_other = forge.ClusterTarget {cluster = "gke_acme_a100", namespace = "ml-research"}

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [
        forge.MLStack {cluster = _gpu, remediation = forge.Remediation {}}
        forge.MLStack {cluster = _off, remediation = forge.Remediation {mode = "off"}}
        forge.MLStack {cluster = _other, remediation = forge.Remediation {namespaces = ["research"]}}
    ]
})

_cms = [m for m in _out.manifests if m.kind == "ConfigMap" and m.metadata.name == "forge-ml-remediation"]
_ns = lambda ctx: str, name: str -> [any] {
    [m for m in _out.manifests if m.kind == "Namespace" and m.metadata.name == name and m.metadata.labels["forge.dev/cluster"] == ctx]
}

assert_one_per_non_off_stack = [c.metadata.labels["forge.dev/cluster"] for c in _cms] == ["gke_acme_h100", "gke_acme_a100"]
assert_policy_is_the_entry = json.encode(json.decode(_cms[0].data["policy.json"])) == json.encode(_out.ml_remediation[0]) and json.encode(json.decode(_cms[1].data["policy.json"])) == json.encode(_out.ml_remediation[2])
assert_policy_is_compact = " " not in _cms[0].data["policy.json"] and _cms[0].data["policy.json"].startswith("{\"schema\":\"forge.dev/ml-remediation/v1\",\"cluster\":\"gke_acme_h100\",")
assert_namespace = _cms[0].metadata.namespace == "forge-ml" and _cms[1].metadata.namespace == "ml-research"
assert_labels = _cms[0].metadata.labels["forge.dev/component"] == "ml-remediation" and _cms[0].metadata.labels["forge.dev/component-owner"] != "" and _cms[0].metadata.labels["app.kubernetes.io/managed-by"] == "forge"
assert_off_renders_none = len(_out.ml_remediation) == 3 and "gke_acme_tpu" not in [c.metadata.labels["forge.dev/cluster"] for c in _cms]
assert_no_second_primary_namespace = len(_ns("gke_acme_h100", "forge-ml")) == 1
assert_other_namespace_rendered = len(_ns("gke_acme_a100", "ml-research")) == 1
