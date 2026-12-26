"""
Negative test — the owner cannot take the read-only role's name.
"""

# expect: must be lower-case letters, digits and _

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        owner = forge.DatabaseOwner {role = "forge_ro"}
    }]
})
