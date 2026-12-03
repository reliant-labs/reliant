"""
Negative test — a Model ref is digest-pinned with no tag: a tag is mutable.
"""

# expect: must be a digest-pinned OCI reference with no tag

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    models = [forge.Model {name = "m", ref = "registry.example/acme/models/m:v1@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]
})
