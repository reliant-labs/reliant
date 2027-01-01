"""
Negative test — an app's name is unique within the env: it names the app's
service and its ingest key.
"""

# expect: Observability.client_apps names an app twice

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [
            forge.ClientApp {name = "corewake", platform = "ios", app_id = "com.corewake.app"}
            forge.ClientApp {name = "corewake", platform = "android", app_id = "com.corewake.app"}
        ]
    }
})
