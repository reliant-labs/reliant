"""
Negative test — ClientApp.frontend must name a Frontend of the env.
"""

# expect: name a frontend this env does not declare

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", frontend = "mobile"}]
})
