"""
Negative test — an app's name is unique within Bundle.client_apps.
"""

# expect: Bundle.client_apps names an app twice

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [
        forge.ClientApp {name = "corewake", platform = "ios", app_id = "com.corewake.app"}
        forge.ClientApp {name = "corewake", platform = "android", app_id = "com.corewake.app"}
    ]
})
