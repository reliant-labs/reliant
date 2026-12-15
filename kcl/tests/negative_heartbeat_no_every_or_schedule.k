"""
Negative test — a heartbeat with neither every nor schedule has nothing to be late against.
"""

# expect: exactly one

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {heartbeats = [forge.Heartbeat {name = "nightly"}]}
    }
})
