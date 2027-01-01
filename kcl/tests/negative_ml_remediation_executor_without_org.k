"""
Negative test — an executor that reports to the control plane needs the
organization: control-plane#4871's workload-identity exchange is bound to an
org and refuses one that names none, so rendering it without org_id would
ship an executor that can never authenticate.
"""

# expect: forge.RemediationExecutor reports to the control plane
# expect: set `org_id =

import forge

_gpu = forge.ClusterTarget {cluster = "gke_acme_h100", namespace = "forge-ml", connected_cluster = "h100"}

output = forge.render(forge.Bundle {
    project = "acme", env = "prod", cluster_target = _gpu
    control_plane = forge.ControlPlane {endpoint = "https://cp.example.com"}
    ml_stacks = [forge.MLStack {cluster = _gpu, remediation = forge.Remediation {
        executor = forge.RemediationExecutor {image = "ghcr.io/reliant-labs/forge-ml-remediator:v1.0.0@sha256:" + "a" * 64, org_id = " "}
    }}]
})
