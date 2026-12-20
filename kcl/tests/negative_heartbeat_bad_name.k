"""
Negative test — a heartbeat name is what a job checks in with, so it is a plain
lowercase token.
"""

# expect: Heartbeat.name 'Nightly Job'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {heartbeats = [forge.Heartbeat {name = "Nightly Job", every = "24h"}]}
    }
})
