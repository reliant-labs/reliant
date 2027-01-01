"""
Negative test — two heartbeats with one name would check in as one job.
"""

# expect: names a heartbeat twice

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {
            heartbeats = [
                forge.Heartbeat {name = "nightly", every = "24h"}
                forge.Heartbeat {name = "nightly", every = "1h"}
            ]
        }
    }
})
