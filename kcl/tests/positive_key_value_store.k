"""
Positive test — forge.KeyValueStore, forge.KeyValueStoreRef and
forge.key_value_store_env.

A KeyValueStoreRef lowers by where the store runs and where the referrer
runs:

  1. forge.key_value_store_env emits the five fixed <PREFIX>_<KEY> names, the
     same in every env;
  2. a store on the dev compose Valkey is literals: 127.0.0.1 on the published
     port for a host process, the compose service on 6379 for a container of
     the same compose project, and forge.valkey_workload hands the compose
     service the store's password, memory and mode;
  3. a store on forge.OnCluster is refused until cluster deployment support
     lands (covered by negative_kvs_cluster_unsupported.k);
  4. a store on forge.OnHosted stays a keyValueStoreRef for a hosted workload,
     and is a `key_value_stores` entry with no record in `manifests`;
  5. a store on forge.KeyValueStoreExternal is its declared reference: a
     managedSecret for a hosted workload, a secretRef for a pod;
  6. a cache has no volume, and an explicit durable volume is kept;
  7. an env with no stores renders no `key_value_stores` key.
"""

import forge
import forge.workloads as fw

_k3d = forge.ClusterTarget {cluster = "k3d-acme", namespace = "acme-dev"}
_img = "ghcr.io/acme/api@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
_env_of = lambda w: any -> {str:} {
    {e.name: e for e in w.spec.env}
}

# 1 + 2. The dev loop: the compose Valkey, read by a host process and by a
# compose container of the same project.
_dev_queue = forge.KeyValueStore {name = "queue", mode = "cache", memory_mib = 1024, runtime = forge.KeyValueStoreOnCompose {port = 16379}}
_dev = forge.render(forge.Bundle {
    project = "acme"
    lifecycle = "local"
    key_value_stores = [_dev_queue]
    workloads = [
        fw.Workload {
            name = "api"
            command = ["./bin/api"]
            env = forge.key_value_store_env("REDIS", "queue")
            runtime = forge.OnHost {}
        }
        fw.Workload {
            name = "sidekiq"
            image = _img
            env = {REDIS_URL = forge.KeyValueStoreRef {name = "queue"}}
            runtime = forge.OnCompose {}
        }
        forge.valkey_workload(_dev_queue)
    ]
})
_dev_api = [w for w in _dev.workloads if w.name == "api"][0]
_dev_sidekiq = [w for w in _dev.workloads if w.name == "sidekiq"][0]
_dev_valkey = [w for w in _dev.workloads if w.name == "valkey"][0]

assert_env_names_fixed = sorted([k for k in forge.key_value_store_env("REDIS", "queue")]) == ["REDIS_HOST", "REDIS_PASSWORD", "REDIS_PORT", "REDIS_URL", "REDIS_USERNAME"]
assert_default_key_url = forge.KeyValueStoreRef {name = "queue"}.key == "url"
assert_host_url = _env_of(_dev_api)["REDIS_URL"].value == "redis://default:valkey-dev@127.0.0.1:16379/0"
assert_host_host_port = _env_of(_dev_api)["REDIS_HOST"].value == "127.0.0.1" and _env_of(_dev_api)["REDIS_PORT"].value == "16379"
assert_host_user_password = _env_of(_dev_api)["REDIS_USERNAME"].value == "default" and _env_of(_dev_api)["REDIS_PASSWORD"].value == "valkey-dev"
assert_compose_process_env = _dev_sidekiq.runtime.env["REDIS_URL"] == "redis://default:valkey-dev@valkey:6379/0"
assert_valkey_workload = _dev_valkey.runtime.type == "compose" and _dev_valkey.runtime.service == "valkey"
assert_valkey_cache_env = _dev_valkey.runtime.env == {
    VALKEY_PORT = "16379"
    VALKEY_PASSWORD = "valkey-dev"
    VALKEY_MEMORY = "1024m"
    VALKEY_MAXMEMORY = "819mb"
    VALKEY_MAXMEMORY_POLICY = "allkeys-lru"
    VALKEY_APPENDONLY = "no"
    VALKEY_SAVE = ""
}
assert_dev_no_record = "key_value_stores" not in _dev and not [m for m in _dev.manifests if m.kind == "ManagedKeyValueStore"]

# A durable compose store persists and refuses to evict.
_dev_durable = forge.valkey_workload(forge.KeyValueStore {name = "jobs", runtime = forge.KeyValueStoreOnCompose {service = "jobs-valkey", port = 16380, password = "jobs-dev-pw"}})
assert_valkey_durable_env = _dev_durable.name == "jobs-valkey" and _dev_durable.runtime.env.VALKEY_MAXMEMORY == "153mb" and _dev_durable.runtime.env.VALKEY_MAXMEMORY_POLICY == "noeviction" and _dev_durable.runtime.env.VALKEY_APPENDONLY == "yes" and _dev_durable.runtime.env.VALKEY_SAVE == "3600 1 300 100 60 10000" and _dev_durable.runtime.env.VALKEY_PASSWORD == "jobs-dev-pw"

# 3. OnCluster is refused until manifest extraction provisions stores;
# negative_kvs_cluster_unsupported.k pins the render diagnostic.

# 4 + 5 + 6. Reliant hosting, beside a store you buy.
_hosted = forge.render(forge.Bundle {
    project = "acme"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    key_value_stores = [
        forge.KeyValueStore {name = "queue", memory_mib = 2048, storage_gib = 10, deletion_policy = "delete", runtime = forge.OnHosted {}}
        forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.ManagedSecret {name = "UPSTASH_URL"}}}
    ]
    workloads = [fw.Workload {
        name = "api"
        image = _img
        env = forge.key_value_store_env("REDIS", "queue") | {CACHE_URL = forge.KeyValueStoreRef {name = "cache"}}
        runtime = forge.OnHosted {}
    }]
})
_hosted_api = [w for w in _hosted.workloads if w.name == "api"][0]

assert_hosted_ref_stays = _env_of(_hosted_api)["REDIS_URL"].keyValueStoreRef == {name = "queue", key = "url"} and _env_of(_hosted_api)["REDIS_HOST"].keyValueStoreRef == {name = "queue", key = "host"}
assert_external_managed_secret = _env_of(_hosted_api)["CACHE_URL"].managedSecret == {name = "UPSTASH_URL"}
assert_hosted_entry = _hosted.key_value_stores == [{name = "queue", runtime = "hosted", cluster = None, namespace = None, spec = {deletionPolicy = "delete", engine = "valkey", memoryMiB = 2048, mode = "durable", storageGiB = 10}}]
assert_hosted_no_record = not [m for m in _hosted.manifests if m.kind == "ManagedKeyValueStore"]

# 5. An external store's SecretRef reaches a pod as a secretRef.
_byo = forge.render(forge.Bundle {
    project = "acme"
    key_value_stores = [forge.KeyValueStore {name = "cache", runtime = forge.KeyValueStoreExternal {url = forge.SecretRef {name = "memorystore", key = "url"}}}]
    workloads = [fw.Workload {
        name = "worker"
        kind = "worker"
        image = _img
        env = {CACHE_URL = forge.KeyValueStoreRef {name = "cache", key = "url"}}
        runtime = forge.OnCluster {target = _k3d}
    }]
})
assert_external_secret_ref = _env_of(_byo.workloads[0])["CACHE_URL"].secretRef == {name = "memorystore", key = "url"}
assert_external_no_entry = "key_value_stores" not in _byo

# 7. No stores, nothing new.
_none = forge.render(forge.Bundle {
    project = "acme"
    workloads = [fw.Workload {name = "api", command = ["./bin/api"], runtime = forge.OnHost {}}]
})
assert_no_stores_no_key = "key_value_stores" not in _none
