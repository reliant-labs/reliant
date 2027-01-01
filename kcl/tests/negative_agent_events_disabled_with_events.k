"""
Negative test — enabled = False beside events lets nothing through, so the events are a contradiction.
"""

# expect: enabled = False lets nothing through

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    agent_events = forge.AgentEvents {enabled = False, events = ["release.*"]}
})
