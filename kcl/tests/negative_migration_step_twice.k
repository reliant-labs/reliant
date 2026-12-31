"""
Negative test — one database is migrated by two steps.
"""

# expect: a database is migrated by one step

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {name = "app", migrations = forge.DatabaseMigrations {dir = "migrations", driver = "goose"}}]
    migration_steps = [forge.MigrationStep {database = "app", database_url = "A", gate = "one"}, forge.MigrationStep {database = "app", database_url = "B", gate = "two"}]
})
