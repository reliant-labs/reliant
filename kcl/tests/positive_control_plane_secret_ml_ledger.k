"""
Positive test — forge.ControlPlaneSecret of kind ml_ledger_token: a training
workload's ledger credential (scope ml:ledger, bound to the env) and the
control plane's URL, docs/proposals/ml-training-ledger.md.

It renders as a RECORD with the kind's two keys and no value, it is not a
required_secrets entry, and forge wires it into NO workload: a cluster workload
in the same namespace gets no ledger volume and no ledger env, and the
telemetry token beside it is still wired as before. A training pod mounts it
by name at ML_LEDGER_DIR.
"""

import forge
import forge.workloads as fw

_prod = forge.ClusterTarget {
    cluster = "gke_acme_prod"
    namespace = "ml"
    connected_cluster = "acme-prod"
    platform = "amd64"
}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    cluster_target = _prod
    control_plane_secrets = [
        forge.ControlPlaneSecret {
            name = "reliant-otel-auth"
            cluster = _prod
        }
        forge.ControlPlaneSecret {
            name = "reliant-ml-ledger"
            cluster = _prod
            kind = "ml_ledger_token"
            reason = "training-run ledger"
        }
    ]
    workloads = [
        fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _prod}}
    ]
})

_cps = {s.name: s for s in output.control_plane_secrets}
assert_two_records = len(_cps) == 2
_ledger = _cps["reliant-ml-ledger"]
assert_ledger_kind = _ledger.kind == "ml_ledger_token"
assert_ledger_keys_not_values = _ledger.keys == ["token", "url"]
assert_ledger_namespace = _ledger.namespace == "ml"
assert_ledger_connected = _ledger.connected_cluster == "acme-prod"
assert_ledger_optional = "required" not in _ledger or not _ledger.required
assert_ledger_reason = _ledger.reason == "training-run ledger"
assert_not_a_required_secret = len(output.required_secrets or []) == 0

# The contract a training pod mounts by name.
assert_ledger_mount_names = forge.ML_LEDGER_VOLUME == "forge-ml-ledger" and forge.ML_LEDGER_DIR == "/var/run/secrets/forge/ml-ledger" and forge.ML_LEDGER_TOKEN_FILE == "token"
assert_kind_keys_constant = forge.CONTROL_PLANE_SECRET_KINDS["ml_ledger_token"] == ["token", "url"]

# forge wires the ledger credential into no workload; the telemetry token in
# the same namespace is still wired, so the kinds do not bleed into each other.
_api = {w.name: w for w in output.workloads}["api"]
_vols = [v.name for v in _api.spec.volumes]
_env = {e.name: e for e in _api.spec.env}
assert_api_gets_no_ledger_volume = "forge-ml-ledger" not in _vols
assert_api_gets_no_ledger_env = "FORGE_ML_LEDGER_URL" not in _env and "FORGE_ML_LEDGER_TOKEN_FILE" not in _env
assert_api_still_gets_the_otlp_token = _vols == ["forge-otlp-auth"] and _env["OTEL_EXPORTER_OTLP_HEADERS_FILE"].value == "/var/run/secrets/forge/otlp/headers"
