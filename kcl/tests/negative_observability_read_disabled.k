"""Observability.read needs telemetry on."""

# expect: Observability.read is declared with enabled = False

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        enabled = False
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://p.example.com"}}
    }
})
