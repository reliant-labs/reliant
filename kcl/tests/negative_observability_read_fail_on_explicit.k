"""ObservabilityRead.fail_on_explicit names only release health findings."""

# expect: ObservabilityRead.fail_on_explicit names

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {
            prometheus = forge.PrometheusRead {url = "http://localhost:9090"}
            fail_on_explicit = ["error_rate", "not_a_finding"]
        }
    }
})
