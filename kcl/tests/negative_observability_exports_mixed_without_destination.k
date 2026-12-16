"""
Negative test — exports with no destination in an env that runs a hosted
workload AND one forge runs (host). The hosted part needs no destination (the
platform's gateway forwards it), but the host workload's telemetry rides the
local forwarder, which fans out only what it forwards to `destination`.
"""

# expect: Observability.exports needs a destination

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {
        local_port = 4318
        exports = [forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"}]
    }
    workloads = [
        fw.Workload {name = "web", image = "demo", runtime = forge.OnHosted {}}
        fw.Workload {name = "api", build = _go, args = ["api"], runtime = forge.OnHost {}}
    ]
})
