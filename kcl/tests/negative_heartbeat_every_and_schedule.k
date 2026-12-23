"""
Negative test — a heartbeat is judged by a gap or by a schedule, never both.
"""

# expect: set every (a duration, e.g. 24h) or schedule

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {heartbeats = [forge.Heartbeat {name = "nightly", every = "24h", schedule = "0 3 * * *"}]}
    }
})
