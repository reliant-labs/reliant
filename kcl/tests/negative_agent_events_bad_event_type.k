"""
Negative test — an event type that is neither '<domain>.<event>' nor '<domain>.*'.
"""

# expect: each must be '<domain>.<event>' or '<domain>.*'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    agent_events = forge.AgentEvents {events = ["release"]}
})
