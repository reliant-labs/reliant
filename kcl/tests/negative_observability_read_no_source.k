"""ObservabilityRead names a source."""

# expect: ObservabilityRead declares no source

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        read = forge.ObservabilityRead {}
    }
})
