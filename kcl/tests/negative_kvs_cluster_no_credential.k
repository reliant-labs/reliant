"""
Negative test — a store on forge.OnCluster needs its credential Secret
(forge-kvs-<name>) supplied: its Valkey reads its password from it, so with
nothing supplying it the pod would never start. A store declaration alone is
refused, before deploy sees a manifest it cannot run.
"""

# expect: Bundle.key_value_stores [queue] are on forge.OnCluster
# expect: forge-kvs-<name>
# expect: forge.key_value_store_secret
# expect: forge.FileSecrets

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {
        name = "queue"
        runtime = forge.OnCluster {
            target = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
        }
    }]
})
