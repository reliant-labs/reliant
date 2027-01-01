"""
Positive test — a workload's env reaches the wire in the order it was declared,
literals and references interleaved, and `env` keeps its place among the spec's
keys. Literals and references are lowered by different paths (render.k,
_spec_json), so a lowering that wrote one group after the other would reorder
the list and every recorded render with it.
"""

import forge
import forge.workloads as fw

_api = fw.Workload {
    name = "api"
    image = "localhost:5050/demo"
    command = ["/api"]
    ports = [fw.Port {name = "http", port = 8080}]
    env = {
        DATABASE_URL = forge.SecretRef {name = "db-credentials", key = "database-url"}
        LOG_LEVEL = "info"
        POD_IP = forge.FieldRef {path = "status.podIP"}
        EMPTY = ""
        FEATURE_MAP = forge.ConfigMapRef {name = "features", key = "map"}
        AT_THE_LIMIT = "x" * 32768
    }
}

_t = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [
        _api | {runtime = forge.OnCluster {target = _t}}
        fw.Workload {name = "bare", image = "localhost:5050/bare", runtime = forge.OnCluster {target = _t}}
    ]
})
_spec = output.workloads[0].spec
_keys = [k for k in _spec]

assert_declared_order = [e.name for e in _spec.env][:6] == ["DATABASE_URL", "LOG_LEVEL", "POD_IP", "EMPTY", "FEATURE_MAP", "AT_THE_LIMIT"]
assert_literals = _spec.env[1] == {name = "LOG_LEVEL", value = "info"} and _spec.env[3] == {name = "EMPTY", value = ""}
assert_references = _spec.env[0].secretRef.key == "database-url" and _spec.env[2].fieldRef.fieldPath == "status.podIP"
assert_value_at_the_limit = len(_spec.env[5].value) == 32768
assert_env_keeps_its_place = _keys == sorted(_keys)
assert_other_workload_has_only_derived_env = all e in output.workloads[1].spec.env { e.name.startswith("OTEL_") }
