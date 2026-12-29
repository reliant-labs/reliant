"""
Negative test — a HOSTED cron's sidecar must be native (ADR 0002 §3).

Reliant Cloud runs sidecars on every kind it runs, a cron's included, but a Job's pod
finishes only when every regular container exits. A plain sidecar runs until
it is killed, so the run would never complete: it would hold its metered
reservation to its deadline and, under concurrencyPolicy Forbid, skip every
tick after it. A native sidecar (an initContainer with restartPolicy Always)
is stopped by the kubelet after the main container exits
(positive_hosted_sidecars.k). The refusal names the workload and the fix.
"""

# expect: nightly
# expect: sidecar proxy
# expect: set native = True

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
