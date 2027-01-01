"""PrometheusRead.url carries no user info: a credential never sits in KCL."""

# expect: with no user info

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://admin:pw@prometheus.example.com"}}
    }
})
