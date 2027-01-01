"""PrometheusRead.selector must leave every version in scope."""

# expect: names the version label 'service_version'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://p.example.com", selector = {service_version = "v1"}}}
    }
})
