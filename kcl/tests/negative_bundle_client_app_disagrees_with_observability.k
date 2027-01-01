"""
Negative test — an app on both lists is one app, so the two declarations must agree.
"""

# expect: is declared on both Bundle.client_apps and Observability.client_apps with different values

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "ios", app_id = "com.corewake.app"}]
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "corewake", platform = "ios", app_id = "com.other.app"}]
    }
})
