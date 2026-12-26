"""
Positive test — slice 6: the run triggers hang and straggler, with
restart_workers and dump, render into output.ml_remediation in act mode.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_img = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "b" * 64

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
        mode = "act", namespaces = ["research"]
        rules = [forge.RemediationRule {on = "hang", do = ["dump", "restart_workers", "resume"], after = "2m"}
                 forge.RemediationRule {on = "straggler", do = ["cordon_node", "replace", "resume"], after = "15m", approve = True}]
        executor = forge.RemediationExecutor {image = _img}
    }}]
})

_rules = _out.ml_remediation[0].rules
assert_hang = _rules[0].on == "hang" and _rules[0].do == ["dump", "restart_workers", "resume"] and _rules[0].after == "2m"
assert_straggler = _rules[1].on == "straggler" and _rules[1].do == ["cordon_node", "replace", "resume"] and _rules[1].approve
