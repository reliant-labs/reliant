"""
Negative test — timezone is the zone of a schedule; with every it would silently mean nothing.
"""

# expect: timezone is the zone of schedule

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {heartbeats = [forge.Heartbeat {name = "nightly", every = "24h", timezone = "Europe/Berlin"}]}
    }
})
