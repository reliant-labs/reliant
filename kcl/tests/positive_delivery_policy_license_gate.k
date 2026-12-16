"""
Positive test — a license gate on a self-hosted env: recorded with its lists
and exemptions sorted, mode enforce by default.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    delivery_policy = forge.DeliveryPolicy {
        license_gate = forge.LicensePolicy {
            deny = ["SSPL-1.0", "AGPL-3.0"]
            exemptions = [
                forge.LicenseExemption {package = "pkg:pypi/psycopg2", reason = "LGPL, dynamically linked", expires = "2027-06-30"}
                forge.LicenseExemption {package = "ghostscript", reason = "commercial license bought", expires = "2027-01-31"}
            ]
        }
    }
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_g = output.delivery_policy.license_gate
assert_mode = _g.mode == "enforce"
assert_sorted = _g.deny == ["AGPL-3.0", "SSPL-1.0"] and _g.allow == []
assert_exemptions = [e.package for e in _g.exemptions] == ["ghostscript", "pkg:pypi/psycopg2"]
