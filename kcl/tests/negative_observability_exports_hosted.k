"""
Negative test — exports in an env with hosted workloads. A forge.OnHosted workload's telemetry goes to
the platform's gateway, whose build has no exporter to fan out with; forwarding only the
part of the env forge runs would silently miss the rest, so the render refuses.
"""

# expect: Bundle.observability.exports [honeycomb] cannot be forwarded
# expect: ([web])

import forge
import forge.workloads as fw

_go = forge.GoBuild {cmd = "./cmd/demo", output_name = "demo"}

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {
        local_port = 4318
        destination = forge.ObservabilityDestination {endpoint = "http://localhost:4320"}
        exports = [forge.TelemetryExport {name = "honeycomb", kind = "otlp", endpoint = "https://api.honeycomb.io"}]
    }
    workloads = [fw.Workload {name = "web", image = "demo", runtime = forge.OnHosted {}}]
})
