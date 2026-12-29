"""
Positive: an imagePullSecret read from a store is rendered with the Secret type
kubelet requires, whether `.dockerconfigjson` is copied from the store or
templated from the registry's parts.
"""

import forge

_bundle = forge.Bundle {
    project = "demo"
    env = "prod"
    openbao = forge.OpenBao {}
    cluster_target = forge.ClusterTarget {cluster = "hub", namespace = "app", platform = "amd64"}
    required_secrets = [
        forge.ExternalSecret {
            name = "ghcr-pull"
            namespace = "app"
            keys = [".dockerconfigjson"]
            source = forge.StoreSource {
                store = forge.OpenBaoStore {}
                data = {".dockerconfigjson" = "GHCR_DOCKERCONFIGJSON"}
                secret_type = "kubernetes.io/dockerconfigjson"
            }
        }
    ]
}

output = forge.render(_bundle)

_es = [m for m in output.manifests if m.kind == "ExternalSecret" and m.metadata.name == "ghcr-pull"]
assert_one_external_secret = len(_es) == 1
assert_rendered_type = _es[0].spec.target.template.type == "kubernetes.io/dockerconfigjson"
assert_rendered_key = [d.secretKey for d in _es[0].spec.data] == [".dockerconfigjson"]
