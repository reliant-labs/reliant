"""
Negative test — a Sentry export without its organization slug.
"""

# expect: TelemetryExport 'errors' (kind sentry) needs `org_slug`

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        exports = [forge.TelemetryExport {
            name = "errors", kind = "sentry"
            credential = forge.ObservabilitySecretRef {name = "sentry", key = "token"}
        }]
    }
    workloads = [fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}]
})
