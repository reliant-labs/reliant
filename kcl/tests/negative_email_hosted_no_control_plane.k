"""
Negative test — a hosted Email (an Email that binds no runtime is one) needs a control plane to publish to.
"""

# expect: are on forge.OnHosted (what an Email that binds no runtime means), which needs control_plane
# expect: needs control_plane = forge.ControlPlane

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    emails = [forge.Email {name = "mail", domain = "mail.acme.com"}]
})
