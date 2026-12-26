"""
Negative test — declared keys are a key set with a key in it.
"""

# expect: JSON Web Key Set

import forge

_hub = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64", connected_cluster = "hub"}

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    cluster_target = _hub
    openbao = forge.OpenBao {
        trusted_clusters = [forge.OpenBaoTrustedCluster {cluster = forge.ClusterTarget {cluster = "gke_edge", namespace = "e", platform = "amd64", connected_cluster = "edge"}, issuer = forge.OpenBaoIssuerKeys {issuer = "https://issuer.example.com", jwks = "{\"keys\": []}"}}]
    }
})
