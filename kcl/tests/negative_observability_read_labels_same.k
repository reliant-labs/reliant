"""PrometheusLabels.service and version differ."""

# expect: service and version name the same label

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://p.example.com", labels = forge.PrometheusLabels {service = "job", version = "job"}}}
    }
})
