"""
Negative test — a client app's crash-free bar is a fraction.
"""

# expect: ClientAppReleaseHealth.crash_free_sessions_min 99.5 must be a fraction from 0 to 1

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app", release_health = forge.ClientAppReleaseHealth {crash_free_sessions_min = 99.5}}]
    }
})
