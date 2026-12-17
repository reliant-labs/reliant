"""Observability.read is refused on an env with anything on forge.OnHosted: its telemetry is the control plane's to read."""

# expect: Observability.read is declared, but
# expect: run on forge.OnHosted, whose telemetry the control plane stores and reads

import forge
import forge.workloads as fw

output = forge.render(forge.Bundle {
    project = "demo"
    control_plane = forge.ControlPlane {}
    observability = forge.Observability {
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://prometheus.example.com"}}
    }
    workloads = [fw.Workload {name = "web", image = "demo", runtime = forge.OnHosted {}}]
})
