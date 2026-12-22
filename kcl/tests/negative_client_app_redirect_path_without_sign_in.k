"""
Negative test — `redirect_path` is the sign-in redirect, so it needs
`sign_in = True`; without it the load error names the fix instead of silently
allowlisting (or silently ignoring) the path.
"""

# expect: redirect_path '/auth/cb' is the sign-in redirect, but the app does not sign in
# expect: Set sign_in = True

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", redirect_path = "/auth/cb"}]
})
