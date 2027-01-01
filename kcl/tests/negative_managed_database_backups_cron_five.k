"""
Negative test — a five-field schedule.
"""

# expect: needs six fields, seconds first

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        backups = forge.DatabaseBackups {destination = "gs://acme/prod", schedule = "0 2 * * *"}
    }]
})
