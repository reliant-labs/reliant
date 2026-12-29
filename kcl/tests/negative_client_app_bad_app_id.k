"""
Negative test — app_id is a bundle identifier or package name.
"""

# expect: app_id 'com.corewake app'

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake app"}]
    }
})
