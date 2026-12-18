"""
Negative test — an event type named twice.
"""

# expect: names an event type twice

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    agent_events = forge.AgentEvents {events = ["issue.new", "issue.new"]}
})
