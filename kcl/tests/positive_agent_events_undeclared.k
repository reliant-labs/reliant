"""
Positive test — an env that declares forge.AgentEvents nowhere renders no
`agent_events` key (every event is eligible), and one that declares it only
on a disabled alert rule renders none either.
"""

import forge
import forge.workloads as fw

_base = forge.Bundle {
    project = "shop"
    env = "prod"
    control_plane = forge.ControlPlane {}
    workloads = [fw.Workload {
        name = "api"
        image = "ghcr.io/acme/api:v1"
        ports = [fw.Port {name = "http", port = 8080, expose = True}]
        runtime = forge.OnHosted {}
    }]
}

_plain = forge.render(_base)
_disabled_only = forge.render(_base | {
    observability = forge.Observability {
        alerts = forge.Alerts {
            rules = [forge.AlertRule {alert = "Retired", expr = "SELECT 1 AS value", enabled = False, agent_events = forge.AgentEvents {enabled = False}}]
        }
    }
})

assert_plain = "agent_events" not in _plain
assert_disabled_only = "agent_events" not in _disabled_only
