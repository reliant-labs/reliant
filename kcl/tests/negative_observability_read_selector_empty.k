"""PrometheusRead.selector values are non-empty: an empty value matches series without the label."""

# expect: an empty value

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://p.example.com", selector = {cluster = ""}}}
    }
})
