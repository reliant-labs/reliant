"""
Negative test — a Sentry export asked for metrics. Sentry's exporter carries traces and logs only.
"""

# expect: TelemetryExport 'errors' (kind sentry) lists signals
# expect: carries only

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        exports = [forge.TelemetryExport {
            name = "errors", kind = "sentry", org_slug = "acme", signals = ["traces", "metrics"]
            credential = forge.ObservabilitySecretRef {name = "sentry", key = "token"}
        }]
    }
    workloads = [fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}]
})
