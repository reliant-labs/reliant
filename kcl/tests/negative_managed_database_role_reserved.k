"""
Negative test — a role name forge keeps for itself.
"""

# expect: must be lower-case letters, digits and _

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        roles = [forge.DatabaseRole {name = "forge_ro"}]
    }]
})
