"""
Negative test — a goal reports at most one conversion per ad platform.
"""

# expect: names a platform twice

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    frontends = [forge.Frontend {
        name = "web", path = "web", type = "vite", port = 5173
        runtime = forge.OnHost {}
        telemetry = forge.BrowserTelemetry {analytics = forge.Analytics {
            goals = [forge.Goal {id = "signup", event = "user_signed_up", ad_conversions = [
                forge.AdConversion {platform = "meta", action = "CompleteRegistration"}
                forge.AdConversion {platform = "meta", action = "Lead"}
            ]}]
        }}
    }]
})
