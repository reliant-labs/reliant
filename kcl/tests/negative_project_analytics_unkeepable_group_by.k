"""
Negative test — a count's group_by may start with '_' (Count accepts it), but
an "aggregate" env keeps every group_by key and the platform cannot keep one
that does not start with a letter or digit, so the env is refused where it is
declared rather than held to off at ingest.
"""

# expect: the platform cannot keep _variant:

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {
            mode = "aggregate"
            counts = [forge.Count {id = "variants", event = "checkout", group_by = ["_variant"]}]
        }
    }
})
