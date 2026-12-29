"""OpenBao.ca_namespaces names namespaces: anything else is refused."""

# expect: OpenBao.ca_namespaces
# expect: RFC-1123 label

import forge

_hub = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-prod", platform = "amd64", connected_cluster = "hub"}

output = forge.render(forge.Bundle {
    project = "acme"
    cluster_target = _hub
    openbao = forge.OpenBao {ca_namespaces = ["Observability_Data"]}
})
