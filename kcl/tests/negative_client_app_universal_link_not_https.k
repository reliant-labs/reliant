"""
Negative test — a universal link is https only.
"""

# expect: universal_link 'http://links.corewake.dev/cb' must be an exact https URL

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", universal_link = "http://links.corewake.dev/cb"}]
})
