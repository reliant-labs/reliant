"""
Negative test — a memory setting with no unit.
"""

# expect: a memory or WAL size is a number with a unit

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        server = forge.DatabaseServer {parameters = forge.PostgresParameters {shared_buffers = "2048"}}
    }]
})
