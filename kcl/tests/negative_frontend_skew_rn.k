"""
Negative test — Frontend.skew on a React Native app, which has no page to
reload onto the backend's release.
"""

# expect: skew is for a web frontend

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    frontends = [forge.Frontend {name = "app", type = "rn", path = "app", skew = forge.FrontendSkew {}, runtime = forge.OnHost {}}]
})
