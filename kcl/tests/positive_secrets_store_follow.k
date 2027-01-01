"""
Positive test — a followed store name floats (no version) and its
ExternalSecret carries forge.dev/secret-follow, which the Go hook turns into
consumer annotations and the namespace's secret roller; a pinned name in the
same source stays pinned, and a source that follows nothing is unmarked.
"""

# kcl-args: env=prod

import forge

_daemon = forge.ClusterTarget {cluster = "gke_acme_us-central1-a_prod-daemon", namespace = "app", platform = "amd64", connected_cluster = "prod-daemon"}
_store = forge.HostedStore {org = "55949942-3ee9-4cfc-bb7c-817bdba75186", env_id = "13b10699-40f1-4b19-b273-4b36a9977cc9"}

_out = forge.render(forge.Bundle {
    project = "fixture"
    cluster_target = _daemon
    control_plane = forge.ControlPlane {}
    external_secrets_operators = [forge.ExternalSecretsOperator {cluster = _daemon}]
    secret_roller = forge.SecretRoller {schedule = "*/15 * * * *", release_owner = "roller"}
    required_secrets = [
        forge.ExternalSecret {
            name = "cp-read"
            namespace = "app"
            keys = ["token", "signing"]
            source = forge.StoreSource {
                store = _store
                data = {"token" = "CP_READ", "signing" = "SIGNING_KEY"}
                pin = {"SIGNING_KEY" = 2}
                follow = ["CP_READ"]
            }
        }
        forge.ExternalSecret {
            name = "plain"
            namespace = "app"
            keys = ["k"]
            source = forge.StoreSource {store = _store, data = {"k" = "PLAIN"}}
        }
    ]
})

_es = {x.metadata.name: x for x in _out.manifests if x.kind == "ExternalSecret"}
_refs = {d.secretKey: d.remoteRef for d in _es["cp-read"].spec.data}
assert_follow_annotation = _es["cp-read"].metadata.annotations["forge.dev/secret-follow"] == "CP_READ"
assert_followed_floats = "version" not in _refs["token"]
assert_pinned_stays = _refs["signing"].version == "2"
assert_plain_unmarked = "annotations" not in _es["plain"].metadata
assert_roller_tuning = _out.secret_roller.schedule == "*/15 * * * *" and not _out.secret_roller.disabled
assert_roller_owner = _out.secret_roller.release_owner == "roller"
