"""
Negative test — ProjectAnalytics.mode (the env's product-analytics ceiling) is one of the four tiers.
"""

# expect: ProjectAnalytics.mode 'anonymous' must be 'off' | 'aggregate' | 'identified' | 'full'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {mode = "anonymous"}
    }
})
