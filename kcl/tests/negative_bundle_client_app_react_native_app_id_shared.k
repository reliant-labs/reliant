"""
Negative test — two react-native apps that sign in cannot share one sign-in scheme.
"""

# expect: share an app_id

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [
        forge.ClientApp {name = "one", platform = "react-native", app_id = "com.corewake.app", sign_in = True}
        forge.ClientApp {name = "two", platform = "react-native", app_id = "com.corewake.app", sign_in = True}
    ]
})
