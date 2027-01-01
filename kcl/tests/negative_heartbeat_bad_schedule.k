"""
Negative test — a schedule is five cron fields or a descriptor; @every is a fixed interval, which is every.
"""

# expect: schedule '@every 6h' must be a five-field cron expression

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {heartbeats = [forge.Heartbeat {name = "nightly", schedule = "@every 6h"}]}
    }
})
