"""
Negative test — a signing react-native app and a legacy (Observability) one
that also signs in cannot share one sign-in scheme: uniqueness spans both
lists, but only among the apps that sign in.
"""

# expect: share an app_id

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "one", platform = "react-native", app_id = "com.corewake.app", sign_in = True}]
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "two", platform = "react-native", app_id = "com.corewake.app", sign_in = True}]
    }
})
