"""
Negative test — an image with no version tag.
"""

# expect: needs a tag that starts with the Postgres version

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        server = forge.DatabaseServer {image = "ghcr.io/cloudnative-pg/postgresql"}
    }]
})
