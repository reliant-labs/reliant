"""
Negative test — an association file is fetched from the exact host over https
on the default port, so a link with a port cannot be bound to an app.
"""

# expect: cannot be bound to an app

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", universal_link = "https://links.corewake.dev:8443/auth/handoff/callback", apple_team_id = "23P64LQTZD", associated_site = "web"}]
})
