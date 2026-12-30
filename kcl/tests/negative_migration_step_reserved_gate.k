"""
Negative test — a step records under a name the ledger keeps for its own verdicts.
"""

# expect: is not a usable gate name

import forge

output = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {name = "app", migrations = forge.DatabaseMigrations {dir = "migrations", driver = "goose"}}]
    migration_steps = [forge.MigrationStep {database = "app", database_url = "DB_URL", gate = "required_gates"}]
})
