"""
Negative test — a role with the owner's name.
"""

# expect: has the owner's name

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        roles = [forge.DatabaseRole {name = "orders_app"}]
    }]
})
