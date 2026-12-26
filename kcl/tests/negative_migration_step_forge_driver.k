"""
Negative test — a step names a database migrated by forge's own migrator.
"""

# expect: name a database that declares no `migrations` with a driver other than forge

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {name = "app", migrations = forge.DatabaseMigrations {}}]
    migration_steps = [forge.MigrationStep {database = "app", database_url = "DB_URL"}]
})
