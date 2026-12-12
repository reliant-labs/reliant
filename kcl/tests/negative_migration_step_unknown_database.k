"""
Negative test — a step names a database the env does not declare.
"""

# expect: name a database that declares no `migrations`

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {name = "app", migrations = forge.DatabaseMigrations {dir = "migrations", driver = "goose"}}]
    migration_steps = [forge.MigrationStep {database = "other", database_url = "DB_URL"}]
})
