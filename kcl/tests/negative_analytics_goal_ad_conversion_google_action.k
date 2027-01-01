"""
Negative test — a Google Ads conversion is named by its conversion action's
resource name, not a free-text label.
"""

# expect: is not a Google Ads conversion action resource name

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    frontends = [forge.Frontend {
        name = "web", path = "web", type = "vite", port = 5173
        runtime = forge.OnHost {}
        telemetry = forge.BrowserTelemetry {analytics = forge.Analytics {
            goals = [forge.Goal {id = "signup", event = "user_signed_up", ad_conversions = [
                forge.AdConversion {platform = "google_ads", action = "Sign-up"}
            ]}]
        }}
    }]
})
