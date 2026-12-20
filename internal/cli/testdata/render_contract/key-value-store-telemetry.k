"""
render contract — the default telemetry of a forge.KeyValueStore
(kcl/key_value_store_telemetry.k) on a HOSTED env with observability: a
durable store and a cache, each one `keyvaluestore` target (its pod's
redis_exporter scrape, Valkey log parse, tcp check and dashboard, origin
`default`), and the default alert rules the env's observability records,
scoped to the env and labelled with the store's service: all five for the
durable store, the two that apply to a cache for the cache.
"""
# kcl-args: env="prod"

import forge

output = forge.render(forge.Bundle {
    project = "acme"
    env = "prod"
    control_plane = forge.ControlPlane {}
    secret_provider = forge.HostedSecrets {}
    observability = forge.Observability {}
    key_value_stores = [
        forge.KeyValueStore {name = "job-queue", runtime = forge.OnHosted {}}
        forge.KeyValueStore {name = "sessions", mode = "cache", runtime = forge.OnHosted {}}
    ]
})
