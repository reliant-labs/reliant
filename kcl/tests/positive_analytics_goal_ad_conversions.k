"""
Positive test — a goal names the ad platforms' conversions it is reported as
(`ad_conversions`, read by a server-side conversion forwarder): they render
under the goal, in order; a goal without any renders no key, as before.
"""

import forge

_out = forge.render(forge.Bundle {
    project = "demo"
    frontends = [forge.Frontend {
        name = "web", path = "web", type = "vite", port = 5173
        runtime = forge.OnHost {}
        telemetry = forge.BrowserTelemetry {analytics = forge.Analytics {
            goals = [
                forge.Goal {id = "signup", event = "user_signed_up", ad_conversions = [
                    forge.AdConversion {platform = "google_ads", action = "customers/1234567890/conversionActions/987"}
                    forge.AdConversion {platform = "meta", action = "CompleteRegistration"}
                ]}
                forge.Goal {id = "pricing", route = "/pricing"}
            ]
        }}
    }]
})

output = _out

_goals = _out.frontends[0].telemetry.analytics.goals

assert_ad_conversions_rendered = _goals[0].ad_conversions == [
    {platform = "google_ads", action = "customers/1234567890/conversionActions/987"}
    {platform = "meta", action = "CompleteRegistration"}
]
assert_goal_without_renders_no_key = "ad_conversions" not in _goals[1]
