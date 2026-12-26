"""
Negative test — associated_site names the site serving a universal link's
association files, so declaring it with no universal_link is refused.
"""

# expect: associated_site serves the association files of the app's universal_link, so set universal_link

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "prod"
    client_apps = [forge.ClientApp {name = "corewake", platform = "react-native", app_id = "com.corewake.app", associated_site = "web"}]
})
