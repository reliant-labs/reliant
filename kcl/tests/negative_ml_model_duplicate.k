"""
Negative test — a model name is unique in the env.
"""

# expect: Bundle.models declares model

import forge

_m = forge.Model {name = "m", ref = "registry.example/acme/models/m@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
output = forge.render(forge.Bundle {project = "acme", env = "prod", models = [_m, _m]})
