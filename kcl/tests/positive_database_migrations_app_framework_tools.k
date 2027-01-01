"""
Positive test — the application-framework migration tools are drivers, and
django may name the directory holding manage.py, the repository root.
"""

import forge

_out = forge.render(forge.Bundle {
    project = "shop"
    cluster_target = forge.ClusterTarget {cluster = "c", namespace = "shop-prod"}
    schema_only_databases = [
        forge.Database {name = "app", migrations = forge.DatabaseMigrations {dir = "prisma/migrations", driver = "prisma"}}
        forge.Database {name = "jobs", migrations = forge.DatabaseMigrations {dir = ".", driver = "django"}}
        forge.Database {name = "legacy", migrations = forge.DatabaseMigrations {dir = "db/migrate", driver = "rails"}}
    ]
})

_only = {d.name: d for d in _out.schema_only_databases}

assert_prisma = _only["app"].migrations == {"dir": "prisma/migrations", "driver": "prisma"}
assert_django_root = _only["jobs"].migrations.driver == "django" and _only["jobs"].migrations.dir in [".", ""]
assert_rails = _only["legacy"].migrations == {"dir": "db/migrate", "driver": "rails"}
