"""
Negative test — a step carries the URL itself, not the name of the secret that holds it.
"""

# expect: must be the NAME of a secret

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {name = "app", migrations = forge.DatabaseMigrations {dir = "migrations", driver = "goose"}}]
    migration_steps = [forge.MigrationStep {database = "app", database_url = "postgres://u:pw@db.example.com/app"}]
})
