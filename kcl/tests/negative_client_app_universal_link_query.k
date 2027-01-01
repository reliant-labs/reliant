"""
Negative test — a universal link carries no query.
"""

# expect: must be an exact https URL

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", universal_link = "https://links.corewake.dev/cb?x=1"}]
})
