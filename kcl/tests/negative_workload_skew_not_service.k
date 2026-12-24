"""
Negative test — skew on a worker, which answers no client requests and so
has no client release to check.
"""

# expect: workload 'jobs'
# expect: skew is for a service

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "fixture"
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {name = "jobs", kind = "worker", image = "ghcr.io/acme/jobs:v1", skew = forge.WorkloadSkew {min_client_release = "4f1c2a9b7d3e"}, runtime = forge.OnHosted {}}]
})
