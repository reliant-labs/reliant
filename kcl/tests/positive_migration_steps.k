"""
Positive test — Bundle.migration_steps: the project's own migration tool as a
deploy step.

Pins:
  1. A step on a schema-only database (Supabase-shaped, custom tool) renders
     {database, database_url, gate, timeout_seconds} with the defaults
     (gate "migrations", 900 seconds).
  2. A step may name a gate and a timeout, and a step may target an external
     or a managed database that declares a non-forge driver.
  3. The URL's NAME is rendered, never a URL.
  4. An env with no step renders no `migration_steps` key.
"""

import forge

_bundle = forge.Bundle {
    project = "shop"
    env = "prod"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [forge.Database {
        name = "app"
        migrations = forge.DatabaseMigrations {
            dir = "supabase/migrations"
            driver = "custom"
            apply = ["./scripts/migrate.sh"]
        }
    }]
    external_databases = [forge.ExternalDatabase {
        name = "ledger"
        service = "pgbouncer"
        database = "ledger"
        username = "ledger_ro"
        password_secret = "ledger-ro"
        migrations = forge.DatabaseMigrations {dir = "sql/ledger", driver = "goose"}
    }]
    migration_steps = [
        forge.MigrationStep {database = "app", database_url = "SUPABASE_DB_URL"}
        forge.MigrationStep {database = "ledger", database_url = "LEDGER_DB_URL", gate = "ledger-schema", timeout_seconds = 120}
    ]
}

_out = forge.render(_bundle)
_steps = {s.database: s for s in _out.migration_steps}

assert_two_steps = len(_out.migration_steps) == 2
assert_defaults = _steps["app"] == {"database": "app", "database_url": "SUPABASE_DB_URL", "gate": "migrations", "timeout_seconds": 900}
assert_named = _steps["ledger"] == {"database": "ledger", "database_url": "LEDGER_DB_URL", "gate": "ledger-schema", "timeout_seconds": 120}
assert_no_step_no_key = "migration_steps" not in forge.render(forge.Bundle {project = "shop", env = "prod"})
