"""
Positive test — an executor with no control plane runs offline (Events
only), so it renders without org_id: the org is required only for the
control plane's token exchange. An executor renders only where the env names
its image: neither the default (executor = True) nor a RemediationExecutor
without one runs forge's ML_REMEDIATOR_IMAGE, whether or not a release has
pinned it, in recommend or in act. Those are listed in
output.ml_remediation_no_executor for forge's warning; executor = False and
mode "off" are not.
"""

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml"}
_at = lambda c: str -> forge.ClusterTarget {
    forge.ClusterTarget {cluster = "gke_acme_" + c, namespace = "forge-ml"}
}

_out = forge.render(forge.Bundle {
    project = "acme", env = "dev", cluster_target = _gpu
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
        executor = forge.RemediationExecutor {image = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "a" * 64}
    }}
        forge.MLStack {cluster = _at("default"), remediation = forge.Remediation {}}
        forge.MLStack {cluster = _at("unnamed"), remediation = forge.Remediation {
            mode = "act", namespaces = ["research"], executor = forge.RemediationExecutor {replicas = 1}
        }}
        forge.MLStack {cluster = _at("pin"), remediation = forge.Remediation {
            executor = forge.RemediationExecutor {image = forge.ML_REMEDIATOR_IMAGE}
        }}
        forge.MLStack {cluster = _at("declined"), remediation = forge.Remediation {executor = False}}
        forge.MLStack {cluster = _at("off"), remediation = forge.Remediation {mode = "off"}}
    ]
})

_deps = lambda ctx: str -> [any] {
    [m for m in _out.manifests if m.kind == "Deployment" and m.metadata.name == "forge-ml-remediator" and m.metadata.labels["forge.dev/cluster"] == ctx]
}
_dep = _deps("gke_acme_h100")
_env = {e.name: e.value for e in _dep[0].spec.template.spec.containers[0].env if e.value != Undefined}

assert_renders_offline = len(_dep) == 1 and _env["FORGE_CONTROL_PLANE_URL"] == "" and _env["FORGE_ORG_ID"] == ""

# No object of an executor, its ClusterRole and Namespace included.
_none = lambda c: str -> bool {
    len([m for m in _out.manifests if m.metadata.labels and m.metadata.labels["forge.dev/cluster"] == "gke_acme_" + c and (m.metadata.labels["forge.dev/component"] == "ml-remediation-executor" or m.metadata.name == "forge-ml-remediation" and m.kind == "Namespace")]) == 0
}
assert_no_image_no_executor = _none("default") and _none("unnamed") and _none("declined") and _none("off")
assert_the_pin_runs_where_named = (len(_deps("gke_acme_pin")) == 1) == (forge.ML_REMEDIATOR_IMAGE != "")
_listed = {e.cluster: e for e in _out.ml_remediation_no_executor if e.cluster != "gke_acme_pin"}
assert_listed = sorted([c for c, _ in _listed]) == ["gke_acme_default", "gke_acme_unnamed"]
assert_listed_says = _listed["gke_acme_unnamed"].mode == "act" and not _listed["gke_acme_unnamed"].needs_org_id and _listed["gke_acme_default"].image == forge.ML_REMEDIATOR_IMAGE
