"""
Positive test — quiet renders whether it is declared or left at its default,
and an env that declares no release_health renders no policy (the shape takes
the default in Go).
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_api = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]

_default = forge.render(forge.Bundle {
    project = "demo"
    release_health = forge.ReleaseHealth {}
    workloads = _api
})

output = forge.render(forge.Bundle {
    project = "demo"
    release_health = forge.ReleaseHealth {quiet = "inconclusive"}
    workloads = _api
})

_none = forge.render(forge.Bundle {
    project = "demo"
    workloads = _api
})

assert_default = _default.release_health.quiet == "health_checks"
assert_declared = output.release_health.quiet == "inconclusive"
assert_none = "release_health" not in _none
