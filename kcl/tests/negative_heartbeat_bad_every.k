"""
Negative test — every is a Go duration in s, m and h: a day unit is refused at
render, not when the evaluator parses it.
"""

# expect: every '1d' is not a duration

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {heartbeats = [forge.Heartbeat {name = "nightly", every = "1d"}]}
    }
})
