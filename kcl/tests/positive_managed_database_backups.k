"""
Positive test — ManagedDatabase.backups reaches the cluster record's
clusterSettings: the destination, a daily schedule and the default retention.
"""

import forge

_out = forge.render(forge.Bundle {
    project = "shop"
    env = "prod"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    databases = [
        forge.ManagedDatabase {
            name = "orders"
            spec = {backup = {retentionDays = 14}}
            backups = forge.DatabaseBackups {destination = "gs://acme-db-backups/prod/"}
        }
        forge.ManagedDatabase {
            name = "events"
            backups = forge.DatabaseBackups {
                destination = "s3://acme-db-backups/prod"
                credentials_secret = "events-backup"
                endpoint_url = "http://minio.minio:9000"
                schedule = "0 30 */6 * * *"
                server_name = "events-2"
                restore_server_name = "events"
            }
        }
        forge.ManagedDatabase {name = "plain"}
    ]
})

_records = {m.metadata.name: m for m in _out.manifests if m.kind == "ManagedDatabase"}
_orders = _records["orders"].clusterSettings.backup
_events = _records["events"].clusterSettings.backup

assert_bucket = _orders.bucket == "gs://acme-db-backups/prod"
assert_daily = _orders.schedule == "0 0 2 * * *"
assert_default_retention = _orders.retentionPolicy == "7d"
assert_declared_retention_stays_in_spec = _records["orders"].spec.backup.retentionDays == 14
assert_secret = _events.credentialSecret == "events-backup"
assert_endpoint = _events.endpointURL == "http://minio.minio:9000"
assert_streams = _events.serverName == "events-2" and _events.restoreServerName == "events"
assert_none_undeclared = "clusterSettings" not in _records["plain"]
