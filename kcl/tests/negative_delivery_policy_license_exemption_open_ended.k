"""
Negative test — a license exemption is time-boxed.
"""

# expect: must be a YYYY-MM-DD date

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        license_gate = forge.LicensePolicy {exemptions = [forge.LicenseExemption {package = "ghostscript", reason = "bought", expires = "never"}]}
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})
