"""
Positive test — Workload.test_lanes renders on the workload's output entry,
sorted by name with `required` defaulted to False, and is absent when the
workload declares none.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    workloads = [
        fw.Workload {
            name = "api"
            image = "ghcr.io/acme/api"
            runtime = forge.OnCluster {target = _k3d}
            test_lanes = [forge.TestLane {name = "integration"}, forge.TestLane {name = "unit", required = True}, forge.TestLane {name = "e2e_web"}]
        }
        fw.Workload {name = "worker", kind = "worker", image = "ghcr.io/acme/worker", runtime = forge.OnCluster {target = _k3d}}
    ]
})

_api = [w for w in output.workloads if w.name == "api"][0]
_worker = [w for w in output.workloads if w.name == "worker"][0]
assert_sorted = [l.name for l in _api.test_lanes] == ["e2e_web", "integration", "unit"]
assert_required = [l.required for l in _api.test_lanes] == [False, False, True]
assert_absent_when_undeclared = "test_lanes" not in _worker
