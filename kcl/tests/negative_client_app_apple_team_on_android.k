"""
Negative test — an Apple team id on an Android-only app is a mistake, not a
no-op.
"""

# expect: apple_team_id names an iOS signing team, but platform is 'android'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "android", app_id = "com.corewake.app", universal_link = "https://links.corewake.dev/auth/handoff/callback", apple_team_id = "23P64LQTZD", associated_site = "web"}]
})
