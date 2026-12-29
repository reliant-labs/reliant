"""
Negative test — a required_secrets entry supplies a cluster store's
credential only when it carries every key a forge.KeyValueStoreRef reads, in
the store's own namespace: a Secret with the password alone would start the
Valkey and leave every reference to its url empty.
"""

# expect: Bundle.key_value_stores [queue] are on forge.OnCluster

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    required_secrets = [forge.ExternalSecret {name = "forge-kvs-queue", namespace = "acme-dev", keys = ["password"]}]
    key_value_stores = [forge.KeyValueStore {
        name = "queue"
        runtime = forge.OnCluster {
            target = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
        }
    }]
})
