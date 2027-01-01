"""ReadCredential.token_env is an environment variable name."""

# expect: must be an environment variable name

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {prometheus = forge.PrometheusRead {url = "https://p.example.com", credential = forge.ReadCredential {token_env = "not a var"}}}
    }
})
