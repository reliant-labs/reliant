"""
Negative test — a reload policy with the handshake off.

Without the handshake the tab never learns the backend's release, so a
declared reload could never fire: refused rather than silently inert.
"""

# expect: needs handshake = True

import forge

output = forge.render(forge.Bundle {
    project = "fixture"
    frontends = [forge.Frontend {name = "web", type = "vite", path = "web", skew = forge.FrontendSkew {handshake = False, reload = "navigation"}, runtime = forge.OnBucket {bucket = "gs://acme-web"}}]
})
