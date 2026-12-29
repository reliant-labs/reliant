"""
Negative test — an s3 destination with no credential.
"""

# expect: needs credentials_secret

import forge

output = forge.render(forge.Bundle {
    project = "demo"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "demo"}
    databases = [forge.ManagedDatabase {
        name = "orders"
        backups = forge.DatabaseBackups {destination = "s3://acme/prod"}
    }]
})
