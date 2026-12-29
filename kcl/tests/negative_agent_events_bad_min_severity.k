"""
Negative test — min_severity is critical | warning | info.
"""

# expect: min_severity 'page' must be one of critical, warning, info

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    agent_events = forge.AgentEvents {min_severity = "page"}
})
