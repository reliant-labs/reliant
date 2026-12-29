"""
Negative test — forge.patch_slos naming an SLO the workload does not declare: a typo would patch nothing.
"""

# expect: name no SLO of this workload

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}
_api = fw.Workload {
    name = "api"
    image = "ghcr.io/acme/api"
    runtime = forge.OnCluster {target = _k3d}
    slos = [forge.Slo {name = "availability", availability = forge.SloAvailability {}, target = 0.999}]
}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {}
    workloads = [_api | {slos = forge.patch_slos(_api.slos, {"availabilty": {enabled = False}})}]
})
