"""
render contract — forge.KeyValueStore handed to workloads through
forge.key_value_store_env, lowered by where the store runs. A host process
reads the dev compose Valkey as literals (forge.valkey_workload runs it); a
hosted API reads a hosted store as `keyValueStoreRef` and a store it buys
(forge.KeyValueStoreExternal) as `managedSecret`. The hosted store is a
`key_value_stores` entry. A store on forge.OnCluster is a
ManagedKeyValueStore record in its namespace (manifest extraction expands it
into the Valkey), read by a pod there as `keyValueStoreRef`; on this
forge.FileSecrets env forge mints its password (`password_secret`).
"""
# kcl-args: env="dev"

import forge
import forge.workloads as fw

_build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}
_dev_queue = forge.KeyValueStore {name = "devqueue", runtime = forge.KeyValueStoreOnCompose {port = 16379}}
_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    secret_provider = forge.FileSecrets {path = "secrets/dev.yaml"}
    key_value_stores = [
        _dev_queue
        forge.KeyValueStore {name = "sessions", mode = "cache", runtime = forge.OnHosted {}}
        forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = "UPSTASH_URL"}}}
        forge.KeyValueStore {name = "jobs", memory_mib = 512, runtime = forge.OnCluster {target = _k3d}}
    ]
    workloads = [
        fw.Workload {
            name = "dev"
            build = _build
            args = ["dev"]
            env = forge.key_value_store_env("REDIS", "devqueue")
            runtime = forge.OnHost {}
        }
        forge.valkey_workload(_dev_queue)
        fw.Workload {
            name = "api"
            build = _build
            args = ["api"]
            env = forge.key_value_store_env("SESSIONS", "sessions") | {CACHE_URL = forge.KeyValueStoreRef {name = "cache"}}
            runtime = forge.OnHosted {}
        }
        fw.Workload {
            name = "worker"
            kind = "worker"
            image = "localhost:5051/acme-worker"
            env = {REDIS_URL = forge.KeyValueStoreRef {name = "jobs"}}
            runtime = forge.OnCluster {target = _k3d}
        }
    ]
})
