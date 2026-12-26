"""
Negative test — a discovery issuer is fetched over TLS.
"""

# expect: must be an https:// URL

import forge

_hub = forge.ClusterTarget {cluster = "gke_hub", namespace = "hub", platform = "amd64", connected_cluster = "hub"}

output = forge.render(forge.Bundle {
    project = "demo"
    env = "dev"
    cluster_target = _hub
    openbao = forge.OpenBao {
        trusted_clusters = [forge.OpenBaoTrustedCluster {cluster = forge.ClusterTarget {cluster = "gke_edge", namespace = "e", platform = "amd64", connected_cluster = "edge"}, issuer = forge.OpenBaoIssuerDiscovery {url = "http://issuer.example.com"}}]
    }
})
