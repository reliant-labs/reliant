"""PrometheusRead.selector keys are Prometheus label names, never PromQL."""

# expect: a key is a Prometheus label name

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://p.example.com", selector = {"job=~\".*\"} or vector(1)": "x"}}}
    }
})
