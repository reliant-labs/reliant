"""
Negative test — a HOSTED cron is refused what stays Full-only (ADR 0002 §3).

Hosting runs kind='cron', but the Restricted profile's field mask applies to
it as to every kind: a sidecar is a second container the platform's
single-container policy does not admit, on a run pod as on a service's. The
refusal names the workload and the field.
"""

# expect: nightly
# expect: sidecars

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    workloads = [fw.Workload {
        name = "nightly"
        kind = "cron"
        image = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
        args = ["sweep"]
        schedule = "@daily"
        sidecars = [fw.Container {name = "proxy", image = "gcr.io/cloud-sql-connectors/cloud-sql-proxy:2.14.1"}]
        runtime = forge.OnHosted {}
    }]
})
