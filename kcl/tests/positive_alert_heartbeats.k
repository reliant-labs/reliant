"""
Positive test — forge.Heartbeat on Alerts.heartbeats.

A heartbeat renders as {name, every, grace} with grace defaulted to 10m, for Go
to compile into the HeartbeatMissed default (internal/obsdash/alerts.go). An
env that declares nothing else under alerts still renders the alerts block, and
one with no heartbeats renders no heartbeats key.
"""

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {
            heartbeats = [
                forge.Heartbeat {name = "nightly-recompute", every = "24h", grace = "30m"}
                forge.Heartbeat {name = "balance.sims", every = "6h"}
            ]
        }
    }
})

_plain = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {local_port = 4318, alerts = forge.Alerts {rules = [forge.AlertRule {alert = "A", expr = "SELECT 1 AS value"}]}}
})

_h = output.observability.alerts.heartbeats
assert_two_heartbeats = len(_h) == 2
assert_declared_values = _h[0].name == "nightly-recompute" and _h[0].every == "24h" and _h[0].grace == "30m"
assert_grace_defaults_to_10m = _h[1].grace == "10m"
assert_no_heartbeats_no_key = "heartbeats" not in _plain.observability.alerts
