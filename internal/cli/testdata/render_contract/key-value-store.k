"""
render contract — forge.KeyValueStore handed to workloads through
forge.key_value_store_env, lowered by where the store runs. A host process
reads the dev compose Valkey as literals (forge.valkey_workload runs it); a
hosted API reads a hosted store as `keyValueStoreRef` and a store it buys
(forge.KeyValueStoreExternal) as `managedSecret`. The hosted store is a
`key_value_stores` entry. A store on forge.OnCluster is not here yet: its
ManagedKeyValueStore record expands only once manifest extraction renders
the kind (kcl/tests/positive_key_value_store.k pins the record meanwhile).
"""
# kcl-args: env="dev"

import forge
import forge.workloads as fw

_build = forge.GoBuild {cmd = "./cmd/acme", output_name = "acme"}
_dev_queue = forge.KeyValueStore {name = "devqueue", runtime = forge.KeyValueStoreOnCompose {port = 16379}}

output = forge.render(forge.Bundle {
    project = "acme"
    env = "dev"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [
        _dev_queue
        forge.KeyValueStore {name = "sessions", mode = "cache", runtime = forge.OnHosted {}}
        forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = "UPSTASH_URL"}}}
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
    ]
})
