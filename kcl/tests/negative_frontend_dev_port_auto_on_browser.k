"""
Negative test — `dev_port_auto` is the native Metro opt-in: a browser frontend
declares `port` (default 3000), so setting it on one is rejected.
"""

# expect: dev_port_auto is for a native

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    frontends = [forge.Frontend {
        name = "web", path = "web", type = "vite", dev_port_auto = True
        runtime = forge.OnHost {}
    }]
})
