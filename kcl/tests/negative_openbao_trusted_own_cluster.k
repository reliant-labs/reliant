"""
Negative test — the store's own cluster is already trusted.
"""

# expect: the store itself runs on

import forge

_hub = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64", connected_cluster = "hub"}

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    cluster_target = _hub
    openbao = forge.OpenBao {
        trusted_clusters = [forge.OpenBaoTrustedCluster {cluster = _hub, issuer = forge.OpenBaoIssuerDiscovery {url = "https://issuer.example.com"}}]
    }
})
