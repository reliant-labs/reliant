"""
Positive test — `configRead` on fw.Workload: the least-privilege form of the
config-read defaults in a workload's namespaced Role, carried into the spec
verbatim. Unset carries nothing (the renderer keeps the namespace-wide
defaults); Named carries only the names given, or none. The Go renderer turns
it into rules (pkg/deploy TestConfigReadNamedGrantsOnlyTheNamedObjects).
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [_w | {runtime = forge.OnCluster {target = _k3d}} if not _w.runtime else _w for _w in [
        fw.Workload {
            name = "api"
            image = "localhost:5050/demo"
            configRead = forge.ConfigRead {scope = "Named", secrets = ["api-tls"], configMaps = ["api-settings"]}
        }
        fw.Workload {
            name = "reaper"
            kind = "worker"
            image = "localhost:5050/demo"
            namespacedRBAC = [{apiGroups = ["reliant.dev"], resources = ["workspaces"], verbs = ["list"]}]
            configRead = fw.ConfigRead {scope = "Named"}
        }
        fw.Workload {name = "ctl", kind = "operator", image = "localhost:5050/demo", crds = ["Workspace"], configRead = {scope = "Namespace"}}
        fw.Workload {name = "bare", image = "localhost:5050/demo"}
    ]]
})
_spec = {m.metadata.name: m.spec for m in output.manifests if m.kind == "Workload"}

assert_named = _spec["api"].configRead == {scope = "Named", secrets = ["api-tls"], configMaps = ["api-settings"]}
assert_named_none = _spec["reaper"].configRead == {scope = "Named"}
assert_namespace = _spec["ctl"].configRead == {scope = "Namespace"}
assert_unset_absent = "configRead" not in _spec["bare"]
