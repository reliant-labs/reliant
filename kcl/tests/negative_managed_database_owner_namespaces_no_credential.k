"""
Negative test — copies of a password CloudNativePG generates.
"""

# expect: cannot be copied

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        owner = forge.DatabaseOwner {namespaces = ["shop"]}
    }]
})
