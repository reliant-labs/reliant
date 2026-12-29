"""
Negative test — only django may name the repository root as its migrations
dir: every other tool's migrations are one directory of their own.
"""

# expect: DatabaseMigrations.dir '.' is not a directory inside the repository

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {name = "app", migrations = forge.DatabaseMigrations {dir = ".", driver = "knex"}}]
})
