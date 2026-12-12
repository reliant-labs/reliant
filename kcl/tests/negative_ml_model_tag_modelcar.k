"""
Negative test — a Model modelcar is digest-pinned with no tag, even a digest-looking one.
"""

# expect: modelcar
# expect: must be a digest-pinned image reference with no tag

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    models = [forge.Model {name = "m", ref = "registry.example/acme/models/m@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", modelcar = "registry.example/acme/modelcars/m:sha256-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}]
})
