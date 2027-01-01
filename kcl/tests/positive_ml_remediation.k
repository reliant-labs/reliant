"""
Positive test — forge.Remediation on an MLStack renders the
forge.dev/ml-remediation/v1 policy document as output.ml_remediation, every
key present, with the contract's defaults; mode "off" still renders; a stack
without remediation adds no entry; and an env declaring none renders exactly
as before (no ml_remediation key).
"""

import json
import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_cpu = forge.ClusterTarget {cluster = "gke_acme_cpu", namespace = "forge-ml"}
_tpu = forge.ClusterTarget {cluster = "gke_acme_tpu", namespace = "forge-ml"}

_bundle = lambda stacks: [any] -> any {
    forge.Bundle {project = "acme", env = "prod", cluster_target = _gpu, ml_stacks = stacks}
}

_declared = forge.render(_bundle([
    forge.MLStack {cluster = _gpu, remediation = forge.Remediation {}}
    forge.MLStack {cluster = _cpu}
    forge.MLStack {cluster = _tpu, remediation = forge.Remediation {
        mode = "off"
        namespaces = ["research"]
        queues = ["h100-research"]
        rules = [forge.RemediationRule {on = "node_lost", do = ["replace", "resume"], after = "5m", approve = True}]
        max_actions_per_hour = 0
        max_cordoned = "2"
        signal_max_age = "1h30m"
        notify = ["reliant-inapp", "training-oncall"]
    }}
]))
_plain = forge.render(_bundle([forge.MLStack {cluster = _gpu}]))
_plain_stacks = forge.render(_bundle([forge.MLStack {cluster = _gpu}, forge.MLStack {cluster = _cpu}]))

_defaults = {
    "schema": "forge.dev/ml-remediation/v1"
    "cluster": "gke_acme_h100"
    "mode": "recommend"
    "namespaces": []
    "queues": []
    "gpu_conditions": ["GPUProblem", "NvidiaXid*"]
    "rules": [
        {"on": "gpu_error", "do": ["cordon_node", "replace", "resume"], "after": "", "approve": False}
        {"on": "node_lost", "do": ["replace", "resume"], "after": "", "approve": False}
    ]
    "max_actions_per_hour": 6
    "max_cordoned": "10%"
    "signal_max_age": "10m"
    "notify": []
}
_off = {
    "schema": "forge.dev/ml-remediation/v1"
    "cluster": "gke_acme_tpu"
    "mode": "off"
    "namespaces": ["research"]
    "queues": ["h100-research"]
    "gpu_conditions": ["GPUProblem", "NvidiaXid*"]
    "rules": [{"on": "node_lost", "do": ["replace", "resume"], "after": "5m", "approve": True}]
    "max_actions_per_hour": 0
    "max_cordoned": "2"
    "signal_max_age": "1h30m"
    "notify": ["reliant-inapp", "training-oncall"]
}

assert_one_entry_per_declaring_stack = len(_declared.ml_remediation) == 2
assert_defaults = json.encode(_declared.ml_remediation[0], sort_keys=True) == json.encode(_defaults, sort_keys=True)
assert_off_still_renders = json.encode(_declared.ml_remediation[1], sort_keys=True) == json.encode(_off, sort_keys=True)
assert_absent_without_remediation = "ml_remediation" not in _plain and "ml_remediation" not in _plain_stacks
# Beyond ml_remediation, a declared block not "off" adds only its policy
# ConfigMap (positive_ml_remediation_config_map.k), and its entry in
# ml_remediation_no_executor while it names no executor image.
_drop_policy = lambda out: any -> any {
    {k: ([m for m in v if not (m.kind == "ConfigMap" and m.metadata.name == "forge-ml-remediation")] if k == "manifests" else v) for k, v in out if k not in ["ml_remediation", "ml_remediation_no_executor", "ml_stacks"]}
}
assert_no_executor_listed = [e.cluster for e in _declared.ml_remediation_no_executor] == ["gke_acme_h100"] and "ml_remediation_no_executor" not in _plain
assert_rest_unchanged = json.encode(_drop_policy(_declared)) == json.encode({k: v for k, v in forge.render(_bundle([forge.MLStack {cluster = _gpu}, forge.MLStack {cluster = _cpu}, forge.MLStack {cluster = _tpu}])) if k not in ["ml_stacks"]})
