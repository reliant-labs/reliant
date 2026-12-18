"""
Negative test — FrontendSkew.reload is one of prompt, navigation, off.
"""

# expect: FrontendSkew.reload must be one of

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    frontends = [forge.Frontend {name = "web", type = "vite", path = "web", skew = forge.FrontendSkew {reload = "always"}, runtime = forge.OnBucket {bucket = "gs://acme-web"}}]
})
