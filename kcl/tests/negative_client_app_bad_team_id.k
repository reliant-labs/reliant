"""
Negative test — the Apple team id is ten characters.
"""

# expect: apple_team_id 'team' must be the 10-character Apple Developer Team ID

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "ios", app_id = "com.corewake.app", apple_team_id = "team"}]
})
