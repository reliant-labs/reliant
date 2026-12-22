"""
Positive test — slice 7: a loss_spike rule rewinds, with skip_data. A rule
that rewinds defaults to approve = True (a rewind changes the order of the
training data, so a person sees it first) unless it declares approve =
False; every other rule keeps approve = False. skip_data renders only when
set, so a policy without a rewind keeps its digest. The admission policy
admits a rewind's ConfigMap, matched on configmaps.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_img = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "b" * 64

_out = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
        mode = "act", namespaces = ["research"]
        rules = [
            forge.RemediationRule {on = "gpu_error", do = ["cordon_node", "replace", "resume"]}
            forge.RemediationRule {on = "loss_spike", do = ["rewind"], skip_data = True}
        ]
        executor = forge.RemediationExecutor {image = _img}
    }}]
})

_rules = _out.ml_remediation[0].rules
_vap = [m for m in _out.manifests if m.kind == "ValidatingAdmissionPolicy"][0]

assert_gpu_rule_not_approved = _rules[0].approve == False and "skip_data" not in _rules[0]
assert_rewind_defaults_to_approve = _rules[1].on == "loss_spike" and _rules[1].do == ["rewind"] and _rules[1].approve == True and _rules[1].skip_data == True
assert_vap_matches_configmaps = len([r for r in _vap.spec.matchConstraints.resourceRules if r.resources == ["configmaps"]]) == 1
assert_vap_names_the_rewind_keys = len([v for v in _vap.spec.validations if "FORGE_RESUME_FROM" in v.expression and "FORGE_SKIP_DATA" in v.expression]) == 1

_optout = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
        rules = [forge.RemediationRule {on = "loss_spike", do = ["rewind"], approve = False}]
        executor = False
    }}]
})
assert_rewind_approve_false_is_kept = _optout.ml_remediation[0].rules[0].approve == False and "skip_data" not in _optout.ml_remediation[0].rules[0]
