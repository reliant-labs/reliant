"""
Negative test — a dockerconfigjson Secret needs the `.dockerconfigjson` key.
"""

# expect: needs the Secret key `.dockerconfigjson`

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    required_secrets = [forge.ExternalSecret {
        name = "ghcr-pull"
        namespace = "app"
        keys = ["config"]
        source = forge.StoreSource {
            store = forge.OpenBaoStore {}
            data = {"config" = "GHCR_DOCKERCONFIGJSON"}
            secret_type = "kubernetes.io/dockerconfigjson"
        }
    }]
})
