"""
Negative test — failover_quorum without synchronous replication.
"""

# expect: server.failover_quorum is a check on synchronous replication

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        server = forge.DatabaseServer {failover_quorum = True}
    }]
})
