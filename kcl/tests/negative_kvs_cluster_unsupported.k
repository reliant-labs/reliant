# A store declaration alone must fail render, before deploy sees a manifest
# it cannot expand; no referring workload is needed to trigger the refusal.
# expect: forge.KeyValueStore on forge.OnCluster is not yet supported
# expect: ManagedKeyValueStore
# expect: forge.KeyValueStoreExternal
import forge

out = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {
        name = "queue"
        runtime = forge.OnCluster {
            target = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
        }
    }]
})
