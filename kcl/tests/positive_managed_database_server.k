"""
Positive test — ManagedDatabase.server reaches the cluster record's
clusterSettings, holding only what was declared, and nothing else: not the
spec, not the entity contract.
"""

import forge

_out = forge.render(forge.Bundle {
    project = "shop"
    env = "prod"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    databases = [
        forge.ManagedDatabase {
            name = "orders"
            spec = {instances = 3, synchronous = {dataDurability = "required"}}
            server = forge.DatabaseServer {
                image = "ghcr.io/cloudnative-pg/postgresql:17.6"
                resources = {cpuRequestMillicores = 2000, memoryRequestBytes = 7516192768}
                storage_class = "fast"
                node_selector = {"pool" = "database"}
                tolerations = [{key = "pool", value = "database", effect = "NoSchedule"}]
                spread = True
                locale = "en_US.UTF8"
                failover_quorum = True
                parameters = forge.PostgresParameters {max_connections = 100, shared_buffers = "2GB"}
                certificate = forge.DatabaseCertificate {issuer = "databases-ca"}
            }
        }
        forge.ManagedDatabase {name = "empty", server = forge.DatabaseServer {}}
    ]
})

_records = {m.metadata.name: m for m in _out.manifests if m.kind == "ManagedDatabase"}
_settings = _records["orders"].clusterSettings

assert_image = _settings.server.image == "ghcr.io/cloudnative-pg/postgresql:17.6"
assert_resources = _settings.server.resources.cpuRequestMillicores == 2000
assert_locale = _settings.server.locale == "en_US.UTF8"
assert_quorum = _settings.server.failoverQuorum
assert_parameters = _settings.server.parameters == {max_connections = 100, shared_buffers = "2GB"}
assert_storage_class = _settings.placement.storageClass == "fast"
assert_spread = _settings.placement.zoneSpread
assert_selector = _settings.placement.nodeSelector == {"pool" = "database"}
assert_toleration = _settings.placement.tolerations[0].value == "database"
assert_empty_block_adds_nothing = "clusterSettings" not in _records["empty"]
assert_not_in_spec = "server" not in _records["orders"].spec
assert_not_in_entity = "server" not in _out.databases[0].spec
assert_certificate = _settings.server.certificate == {issuer = "databases-ca", issuerKind = "ClusterIssuer"}
assert_server_ca = _out.databases[0].server_ca_secret == "orders-server-tls"
assert_no_server_ca = "server_ca_secret" not in _out.databases[1]
