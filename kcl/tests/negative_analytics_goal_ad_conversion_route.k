"""
Negative test — a server-side ad conversion is a product event: a route goal
cannot report one.
"""

# expect: Goal 'pricing' reports ad_conversions but has no `event`

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    frontends = [forge.Frontend {
        name = "web", path = "web", type = "vite", port = 5173
        runtime = forge.OnHost {}
        telemetry = forge.BrowserTelemetry {analytics = forge.Analytics {
            goals = [forge.Goal {id = "pricing", route = "/pricing", ad_conversions = [
                forge.AdConversion {platform = "meta", action = "ViewContent"}
            ]}]
        }}
    }]
})
