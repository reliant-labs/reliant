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
  3. a store on forge.OnCluster is one ManagedKeyValueStore record in its
     namespace, a pod there keeps keyValueStoreRef, and its credential Secret
     is supplied: forge.key_value_store_secret generates the password into
     the store and templates the other four keys from it, and an env on
     forge.FileSecrets has forge mint it (`password_secret`, and a hex
     `generate` entry for it);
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

# 3. A cluster you run, the credential generated into the hosted store.
_hub = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-prod", platform = "amd64", connected_cluster = "hub"}
_kvs_secret = forge.key_value_store_secret("jobs", "acme-data", forge.HostedStore {org = "acme", env_id = "prod"})
_cluster = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    cluster_target = _hub
    openbao = forge.OpenBao {}
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}]
    required_secrets = [_kvs_secret]
    key_value_stores = [forge.KeyValueStore {name = "jobs", namespace = "acme-data", runtime = forge.OnCluster {target = _hub}}]
    workloads = [fw.Workload {
        name = "worker"
        kind = "worker"
        image = _img
        env = forge.key_value_store_env("REDIS", "jobs")
        runtime = forge.OnCluster {target = forge.ClusterTarget {cluster = "gke_acme_us-central1_prod", namespace = "acme-data", platform = "amd64", connected_cluster = "hub"}}
    }]
})
_cluster_records = [m for m in _cluster.manifests if m.kind == "ManagedKeyValueStore"]
_cluster_es = [m for m in _cluster.manifests if m.kind == "ExternalSecret" and m.metadata.name == "forge-kvs-jobs"]

assert_cluster_record = len(_cluster_records) == 1 and _cluster_records[0].metadata.name == "jobs" and _cluster_records[0].metadata.namespace == "acme-data" and _cluster_records[0].metadata.labels["forge.dev/cluster"] == "gke_acme_us-central1_prod" and _cluster_records[0].spec == {deletionPolicy = "retain", engine = "valkey", memoryMiB = 256, mode = "durable", storageGiB = 1}
assert_cluster_entry = _cluster.key_value_stores == [{name = "jobs", runtime = "cluster", cluster = "gke_acme_us-central1_prod", namespace = "acme-data", spec = {deletionPolicy = "retain", engine = "valkey", memoryMiB = 256, mode = "durable", storageGiB = 1}}]
assert_cluster_ref_stays = _env_of(_cluster.workloads[0])["REDIS_URL"].keyValueStoreRef == {name = "jobs", key = "url"}
assert_secret_name_keys = _kvs_secret.name == "forge-kvs-jobs" and _kvs_secret.namespace == "acme-data" and sorted(_kvs_secret.keys) == ["host", "password", "port", "url", "username"]
assert_secret_generated_once = _kvs_secret.source.generate["FORGE_KVS_JOBS_PASSWORD"].kind == "random" and _kvs_secret.source.generate["FORGE_KVS_JOBS_PASSWORD"].encoding == "hex" and _kvs_secret.source.immutable == ["FORGE_KVS_JOBS_PASSWORD"] and _kvs_secret.source.pin["FORGE_KVS_JOBS_PASSWORD"] == 1
assert_secret_url_template = _kvs_secret.source.templates == {url = "redis://default:{{ .password }}@jobs.acme-data.svc:6379/0", host = "jobs.acme-data.svc", port = "6379", username = "default"}
assert_secret_rendered = len(_cluster_es) == 1

# A store-only namespace is created even without a workload targeting it.
_store_only = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {endpoint = "https://api.example.com"}
    cluster_target = _hub
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _hub}]
    required_secrets = [_kvs_secret]
    key_value_stores = [forge.KeyValueStore {name = "jobs", namespace = "acme-data", runtime = forge.OnCluster {target = _hub}}]
})
assert_store_only_namespace = len([m for m in _store_only.manifests if m.kind == "Namespace" and m.metadata.name == "acme-data" and m.metadata.labels["forge.dev/cluster"] == _hub.cluster]) == 1
assert_store_only_secret = len([m for m in _store_only.manifests if m.kind == "ExternalSecret" and m.metadata.namespace == "acme-data"]) == 1

# 3b. A cluster forge creates: forge mints the password into the secret file.
_local = forge.render(forge.Bundle {
    project = "acme"
    secret_provider = forge.FileSecrets {path = "secrets/dev.yaml"}
    key_value_stores = [forge.KeyValueStore {name = "cache-store", mode = "cache", runtime = forge.OnCluster {target = _k3d}}]
})
assert_minted_entry = _local.key_value_stores[0].password_secret == "FORGE_KVS_CACHE_STORE_PASSWORD"
assert_minted_generate = _local.secret_provider.generate["FORGE_KVS_CACHE_STORE_PASSWORD"] == {bytes = 24, encoding = "hex"}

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
