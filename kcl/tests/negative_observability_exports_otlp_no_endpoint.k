"""
Negative test — an OTLP export with no endpoint.
"""

# expect: TelemetryExport 'honeycomb' (kind otlp) needs an absolute http(s) OTLP `endpoint`

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        exports = [forge.TelemetryExport {name = "honeycomb", kind = "otlp"}]
    }
    workloads = [fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}]
})
