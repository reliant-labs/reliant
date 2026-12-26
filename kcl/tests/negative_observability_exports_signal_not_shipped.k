"""
Negative test — an export names a signal the env switched off.
"""

# expect: Observability.exports
# expect: name a signal the env does not ship

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        signals = forge.ObservabilitySignals {metrics = False}
        exports = [forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io", signals = ["traces", "metrics"]}]
    }
    workloads = [fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}]
})
