"""
Negative test — a client app's name is its service.name and its ingest key's
name, so it is a plain lowercase token.
"""

# expect: ClientApp.name 'CoreWake iOS'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "CoreWake iOS", platform = "ios", app_id = "com.corewake.app"}]
    }
})
