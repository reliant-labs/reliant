"""
Negative test — a frontend's funnel step may filter on a where key starting
with '.' or carrying the `product.` prefix (Step accepts both), but an
"aggregate" env keeps every where key and the platform can keep neither, so
the env is refused where it is declared rather than held to off at ingest.
"""

# expect: the platform cannot keep .source, product.plan:

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    observability = forge.Observability {
        local_port = 4318
        analytics = forge.ProjectAnalytics {mode = "aggregate"}
    }
    frontends = [forge.Frontend {
        name = "web", path = "frontends/web", type = "vite", port = 5173
        runtime = forge.OnHost {}
        telemetry = forge.BrowserTelemetry {funnels = [forge.Funnel {
            id = "signup", by = "person", window = "7d"
            steps = ["visit", forge.Step {event = "signup", where = {".source" = "ad", "product.plan" = "pro"}}]
        }]}
    }]
})
