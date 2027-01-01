"""
Negative test — a release input naming a model needs its modelcar: never a
fallback to the ModelPack digest or a tag.
"""

# expect: name a model with no modelcar

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    cluster_target = forge.ClusterTarget {cluster = "k", namespace = "ml"}
    models = [forge.Model {name = "m", ref = "registry.example/acme/models/m@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}]
    manifests = [forge.Manifests {name = "m", release_inputs = {"input:m": "model:m"}, objects = [{apiVersion = "v1", kind = "ConfigMap", metadata.name = "x"}]}]
})
