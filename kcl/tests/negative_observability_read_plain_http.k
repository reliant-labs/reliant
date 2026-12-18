"""PrometheusRead.url is https unless its host is loopback."""

# expect: is plain http

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "http://prometheus.example.com:9090"}}
    }
})
