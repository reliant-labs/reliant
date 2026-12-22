"""
Negative test — ProjectAnalytics.mode / .properties (the env's product-analytics ceiling).
"""

# expect: ProjectAnalytics.properties must be property keys

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {mode = "aggregate", properties = ["product.error_code"]}
    }
})
