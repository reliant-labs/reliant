"""
Positive test — a license gate on an env that delivers through a control
plane renders: the control plane judges it at promote, and forge refuses to
declare it to one that does not advertise enforces-license-gate (that check
needs the control plane's answer, so it runs at deploy, not at render).
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-demo", namespace = "demo-dev"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    delivery_policy = forge.DeliveryPolicy {license_gate = forge.LicensePolicy {mode = "audit", deny = ["AGPL-3.0"]}}
    workloads = [fw.Workload {name = "api", image = "ghcr.io/acme/api", runtime = forge.OnCluster {target = _k3d}}]
})

_g = output.delivery_policy.license_gate
assert_mode = _g.mode == "audit"
assert_deny = _g.deny == ["AGPL-3.0"]
