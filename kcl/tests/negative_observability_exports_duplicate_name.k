"""
Negative test — two exports with one name (it is the exporter id and names the credential's variable).
"""

# expect: Observability.exports names an export twice
# expect: ([honeycomb])

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        exports = [
            forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"}
            forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.eu1.honeycomb.io"}
        ]
    }
    workloads = [fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}]
})
