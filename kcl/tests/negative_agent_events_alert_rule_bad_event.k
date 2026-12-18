"""
Negative test — an alert rule's declaration is checked like any other.
"""

# expect: each must be '<domain>.<event>' or '<domain>.*'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    observability = forge.Observability {
        local_port = 4318
        alerts = forge.Alerts {
            rules = [forge.AlertRule {alert = "A", expr = "SELECT 1 AS value", agent_events = forge.AgentEvents {events = ["Alert.Firing"]}}]
        }
    }
})
