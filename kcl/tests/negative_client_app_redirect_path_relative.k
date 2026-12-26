"""
Negative test — the redirect path starts with a slash.
"""

# expect: redirect_path 'auth/cb' must be an absolute path

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", sign_in = True, redirect_path = "auth/cb"}]
})
