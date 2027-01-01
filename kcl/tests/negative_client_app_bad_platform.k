"""
Negative test — platform is one of ios, android, react-native.
"""

# expect: platform 'flutter' must be ios, android or react-native

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    observability = forge.Observability {
        local_port = 4318
        client_apps = [forge.ClientApp {name = "corewake", platform = "flutter", app_id = "com.corewake.app"}]
    }
})
