---
name: db
description: Database work — SQL migrations as the single schema source of truth, projected by forge generate into entity structs, ORM, CRUD wiring, and frontend pages.
emit: both
---

# Database Work

## The key principle

**Migrations are the source of truth for your database schema.** Not API types, not ORM structs — the SQL files in `db/migrations/` (forge.yaml `database.migrations.dir` moves them; a team keeping goose, atlas, flyway, dbmate or its own command declares `database.migrations.tool` — load `db/own-migration-tool`). The API describes what crosses the wire; the schema describes what the domain stores. Different concerns, different clocks, so they evolve independently:

- **DB-only fields** — audit trails, internal state, denormalized caches, tombstones. Add via migration; no API change.
- **DB-only tables** — bookkeeping, junction tables, event logs, queue state. Create with a migration, query by hand; no API contract, no cross-stack change.

## Migration discipline

- **Migrations are append-only.** Never edit a merged migration — write a new one. Everyone else's local state assumes it is immutable.
- **Roll forward only — never write a down migration.** Recover with a new forward (hotfix) migration; write changes expand-then-contract. `forge lint` (`no-down-migration`) fails on a new down file — see `db/deploy-migrations`.
- **Keep seed data out of migrations.**
- **A destructive change is allowed per file, in the file** — `-- forge:allow-destructive` on a line of that migration; there is no forge.yaml allowlist. See `db/orm-and-safety`.
- **A migration never waits forever for a lock.** Every migration runs under `lock_timeout` (5s) and `statement_timeout` (30m), and a migration whose lock times out is rolled back and retried (5 attempts, growing wait). Override per file with `-- forge:lock-timeout 30s` / `-- forge:statement-timeout 2h` at the top of the file — a long backfill needs the second. See `db/migration-timeouts`.
- **A migration file runs as one transaction.** So `CREATE INDEX CONCURRENTLY` (and the like) must be its file's only statement, and an enum value a file adds cannot be used in that file. `forge lint` refuses both; see `db/orm-and-safety`.
- **Measure what a migration locks and rewrites.** `forge lint --migration-safety` reads the SQL as text; `forge db analyze` runs the pending migrations on a real postgres in a rolled-back transaction and reports the locks each statement took, the tables it rewrote or scanned, and how long it ran (`db-analyze-*` rules). With `--capture` (the directory `FORGE_QUERY_CAPTURE_DIR` named while the tests ran), or as `forge db analyze queries`, it also plans the queries the tests ran and reports each filter, join or ORDER BY … LIMIT no index serves. It needs postgres, so it is a review/full-gate lane, not a fast one — load `db/analyze`.

<!-- @forge-only:start -->
## SQL is the schema language

There is no schema DSL and no proto annotation: `db/migrations/*.up.sql` is the **single source of truth**. `forge generate` applies every up-migration (lexical order) to an ephemeral postgres shadow database, introspects the resulting tables (columns, types, nullability, PKs, indexes), and projects:

- **Entity structs + ORM** — `internal/db/<entity>_orm.go`, mirroring the applied schema: `time.Time` for timestamp columns (never `timestamppb`), pointers for nullable columns, native slices for arrays.
- **CRUD wiring** — `internal/handlers/<svc>/handlers_crud_ops_gen.go` (beside the service's `service.go` and rpc methods), including `<entity>ToProto` / `<entity>FromProto` conversions to the service-proto wire message.
- **Frontend pages, nav, and mocks** for each entity.

`db/migrations/` and `db/queries/` are yours and forge never modifies them; `internal/db/<entity>_orm.go` is regenerated.

There is **no `database:` driver or directory setting**: a service project with `db/migrations/` has a postgres database. A hand-written data layer opts out of the generated ORM with `//forge:no-orm: <why>` in the `internal/db` package doc, or moves the projection beside it with `database.orm.package` — see `db/orm-and-safety`.

## What makes an entity

**The store follows the schema; CRUD wiring follows the wire.** Every applied
table gets an entity struct and `<Entity>Store`, rpcs or not — opt-outs,
naming and keys: `db/store`. CRUD handlers, pages and seed roots exist when
**both halves** exist: a service declares the CRUD RPCs (`Create<X>` /
`Get<X>` / `Update<X>` / `Delete<X>` / `List<Xs>`), and the applied schema has
the matching table (`db/store`, "Naming"). A CRUD RPC whose entity has a wire
message but no table, and no hand-written implementation, **fails `forge
generate`** by name.

## Starting a new entity

**The proto is the only place an entity is declared.** Write the message under a leading `// forge:entity` comment, then run bare `forge scaffold` (`--dry-run` plans; `--service <svc>` narrows): it births every marked message — missing CRUD quintet + owned migration pair — and generates, stubbing each custom RPC pb-through. The marker is consumed at birth only; once the table exists it is inert and evolution is a new migration. Envelope messages are refused even when marked.

There is no CLI field grammar (`forge scaffold entity <name> <field:type ...>` is refused, printing the equivalent message for you): everything an entity needs — enums, `optional` for nullable, `buf.validate` rules, `// forge:read-only` / `// forge:secret` / `// forge:append-only`, a same-row derived column (`// forge:generated <expr>`), and real foreign keys — can only be spelled in the message.

`forge project annotations --kind field --json` is the **authoritative annotation spec** — the proto→column mapping a birth applies, every marker, and the `buf.validate` rules with their db/zod effects. It derives from forge's own renderer, recognizers and descriptors, so trust it over any table, including this one. A rule it omits (`const`, `uuid`, CEL) is still wire-enforced, just not projected.

## Behavior by convention — real columns, no annotations

The columns ARE the declaration. The generators read these off the introspected schema:

| columns | behavior |
|---------|----------|
| `deleted_at` | soft delete: DELETE becomes UPDATE, reads filter `IS NULL`, `ListAll*` is the unfiltered variant; an archive stamp opts out: `db/soft-delete` |
| `created_at` + `updated_at` | ORM-managed timestamps — type-gated: time columns (`TIMESTAMPTZ` et al) or legacy `TEXT` count; anything else (epoch integers) stays plain schema |
| text columns | spanned by the generated list `search` filter |
| `GENERATED ALWAYS AS (…) STORED` | derived column: postgres maintains it, the ORM excludes it from writes, and the seeder skips it |

## Whose rows: `forge:owner=`

A table whose rows belong to someone says so in its migration, and the
generated CRUD ops enforce it themselves. Reads and writes are scoped to the
caller, another tenant's row answers NotFound, and a missing caller is denied:

```sql
COMMENT ON TABLE notes    IS 'forge:owner=folder_id>owner_id';       -- through a foreign key
COMMENT ON TABLE accounts IS 'forge:owner=user:user_id,org:org_id';  -- the user OR their orgs
```

The caller's identity and orgs come from the `crud.OwnerResolver` your `internal/app/providers.go` provides.
A table with authenticated CRUD and no owner declares `forge:public: <why>` or
`forge:unscoped: <why>`, or the `crud-table-unowned` lint flags it. That is
the per-table opt-out for a table that is intentionally shared: the reason is
required (a bare marker is an error) and `forge lint` prints it on every run.
To lower the rule for the whole project instead, set
`lint: {rules: {crud-table-unowned: warn}}` (or `off`) in `forge.yaml`. Forge
writes neither for you: a table `forge scaffold` births without a
`// forge:owner` field declares nothing about its owner, and the scaffold says
so, so the decision is yours to write in a new migration. Until you edit the
born table the lint only warns (`pending: choose an owner`); after that it
gates. The full
grammar, every op's behavior and how overrides compose are in
`db/crud-overrides`.

## Just write postgres

forge is postgres-pinned. Your tests **and** forge's shadow introspection apply `db/migrations/*.up.sql` **verbatim** to a real ephemeral postgres (no Docker — a cached embedded-postgres binary, or a server via `FORGE_TEST_POSTGRES_URL`). There is no portability subset to honor: anything postgres accepts works — `::type` casts, schema-qualified names, `JSONB`, native arrays, generated/identity columns.

Statements the bare ephemeral DB can't satisfy (`CREATE EXTENSION` for an uninstalled extension, a nonexistent role) are skipped by the shadow — they can't affect the table/column model. A failing `CREATE TABLE` / `ALTER TABLE` / `DROP TABLE` / `CREATE INDEX` is a **hard `forge generate` error**, since skipping one would generate an ORM that lies.

## Evolving an entity

Write a migration; the projections follow. Data movement is plain SQL in the same file.

```sql
-- db/migrations/20260115093042_add_bookmark_rating.up.sql
ALTER TABLE bookmarks ADD COLUMN rating BIGINT NOT NULL DEFAULT 0;
UPDATE bookmarks SET rating = 5 WHERE done;
```

```bash
forge generate   # struct, ORM, conversions, pages all pick up the column
```

Wire evolution stays proto: service-proto messages are the **API truth** and evolve independently after the one-time scaffold. The generated conversions map the **intersection** of wire fields and columns by name — wire-only fields never reach the DB, column-only fields never reach the wire.

## Forge DB commands

Each takes `--dsn "$DATABASE_URL"`:

```
forge db migration new <name>      # create an empty migration (up only)
forge db migration rebase <file>   # re-version one the schema already passed
forge db migrate up                # apply pending migrations
forge db migrate status            # show what's applied
forge db migrate force <version>   # clear a dirty migration state (runs no SQL)
forge db migrate force <previous> --stopped-at <dirty>   # step back so it reruns, only if still dirty there
forge db introspect                # show live schema
task dev-psql                      # interactive shell (no --dsn)
```

Versions are **UTC timestamps**; never hand-type one. See **`db/versioning`**.
A release whose migration a target env's schema has already passed is refused
at the cut and the deploy — **`db/release-guard`**.

### Recovering a wedged dev database

Never hand-edit `schema_migrations` or `DROP DATABASE` — measured, two runs did exactly that, having missed the commands above. Match the symptom:

| Symptom | Do this |
|---|---|
| `migration N failed part-way and is marked dirty` — nothing will migrate until the flag clears, and `forge db migrate up` refuses too | repair the schema, then `forge db migrate force N`, then `forge db migrate up` |
| `applied version N is behind latest on disk M` — nothing is broken | `forge db migrate up` |
| dev rows are stale, wrong, or hand-mangled | `forge db seed reset` |

Read `db/recovery` before `forge db migrate force`: it asserts a version without verifying it.

Dev DSN convention: `postgres://postgres:postgres@localhost:5432/<project>?sslmode=disable`

Deployed envs migrate themselves — load the `db/deploy-migrations` skill.

To read an env's rows, `forge db query <env> "<sql>"` (read-only, no `forge:secret` columns): load `db/query`.

To undo a bad write in a deployed env, `forge db restore <env> --to <RFC 3339 time>` declares a NEW managed database restored from the source's backups to that moment, beside the source in `deploy/kcl/<env>/main.k` (`--dry-run` prints the edit). The deploy that ships it creates the copy; the app keeps reading the source until you pass the copy's name where the env passes the source's. It never restores over the source.

Before restoring a hosted database, `forge db backups <env> [--database <name>]` shows what a restore can reach, one block per database of the env on Reliant hosting: the recent base backups (time, kind, status, size), the next scheduled one, the retention, whether WAL archiving is healthy, the earliest and latest restorable time, and the `forge db restore <env> --to <time>` command for that window. It reads the control plane (`DeployService.GetManagedDatabase` and the env's status) and changes nothing. The latest restorable time is the moment of the read while WAL archives continuously (`latest_restorable_basis` `continuous`), and the newest completed base backup when it does not (`last_backup`). A free (claimable) database has no backups (`backups_active` false), and a new one has none until its first completes: both are answers, exit 0. `forge db restore` checks `--to` against the same window and warns when it falls outside it. After the backups it lists the env's restored copies (`DeployService.ListDatabaseRestores`; under `restores` in `--json`): each one's name, source, state, the moment it was restored to (`restored_to`, or `restored_to_latest` with the time it was requested), when it expires unadopted, and, for a ready one, the `forge db restore <env> --adopt <id>` command. A control plane that does not list restores lists none.

`--json` prints one document, schema `forge.db.backups/v1`. It is a public shape: fields are added, never renamed or removed.

```json
{"ok": true, "exit_code": 0, "schema": "forge.db.backups/v1", "environment": "prod",
 "databases": [{"name": "shop", "phase": "ready", "instances": 1, "storage_gib": 10,
  "backups_active": true, "retention_days": 7,
  "earliest_restorable_at": "2026-11-23T03:10:00Z", "latest_restorable_at": "2026-11-30T10:04:07Z",
  "latest_restorable_basis": "continuous", "wal_archiving_healthy": true,
  "last_backup": {"at": "2026-11-30T03:12:05Z", "kind": "scheduled", "status": "completed", "size_bytes": 432013312},
  "last_successful_backup_at": "2026-11-30T03:12:05Z", "next_backup_at": "2026-12-01T03:12:00Z",
  "backups": [{"at": "2026-11-30T03:12:05Z", "kind": "scheduled", "status": "completed", "size_bytes": 432013312}],
  "restore_command": "forge db restore prod --to <time>"}]}
```

- A value the control plane has not observed is absent, never zero (the table prints `-`): `wal_archiving_healthy` with no backup state, the window with no reported floor, `message`, `last_backup_error` and `backup_bytes` (metered backups) when unset. `backups` is `[]` when there are none.
- `phase` is `provisioning`, `ready`, `degraded`, `failed`, `deleting` or `unknown`; a backup's `status` is `running`, `completed`, `failed` (with `error`) or `unknown`, its `kind` `scheduled`, `first` or `manual`.
- `restore_command` adds `--database <name>` when the env has several managed databases.
- `skipped[{name, reason, message}]` names the env's databases not listed: `not_hosted` (a cluster database's backups are CloudNativePG's: `kubectl get backups.postgresql.cnpg.io`) or `not_deployed` (declared since the last deploy).
- On a refusal `databases` is absent, `error` says why and `reason` is stable:

| Exit | `reason` | Meaning |
|---|---|---|
| 0 | | answered: backups, or none yet |
| 1 | `no_managed_database`, `database_not_found`, `database_not_managed` (a `forge.ExternalDatabase`), `not_hosted`, `not_deployed`, or the control plane's | the request is wrong |
| 2 | the control plane's, or `no_control_plane_credential` | forge could not look: signed out, unreachable, or a control plane that does not serve the read |

A restore made in the Reliant web app (a hosted database's Backups) creates a *restored database* the platform runs beside the declared ones. It is not in main.k, and it is discarded 14 days after it is ready unless you adopt it. `forge db restore <env> --adopt <restore-id|name>` writes its declaration beside the source, at the copy's size and with its provenance (the moment it was restored to; for a restore to the latest point, the comment records when it was requested). `--repoint` also switches every reference to the source (`forge.DatabaseRef {name = ...}`, `databaseRef = {name = ...}`, `<source var>.name`) to the copy, and writes nothing unless the render shows every reader moved. `--dry-run` prints the diff, and `--json` gives one `forge.db.restore-adopt/v1` document. The next deploy adopts the copy (its data and id are kept, its expiry stops). The source stays declared, with its data, until you remove it.

`forge db seed apply|status|reset` materializes deterministic dev rows from the applied schema, and `db/seeds/vocab.yaml` teaches it your domain's vocabulary — load the `db/seeding` skill before seeding.

## Declaring a database's schema in the env (several per project)

forge.yaml's `database:` block describes ONE database. A project with several
(a monorepo), or one that keeps its resources in the env declaration, declares
each database's schema on the database itself in `deploy/kcl/<env>/main.k`:

```python
databases = [forge.ManagedDatabase {
    name = "default"                     # the primary: `forge db` acts on it without --db
    dialect = "postgres"                 # the default; mysql, sqlite, … are refused as not supported yet
    migrations = forge.DatabaseMigrations {dir = "db/migrations"}   # driver = "forge" by default
    orm = forge.DatabaseORM {package = "internal/db"}
}]
# A database that is neither provisioned nor reached here — declared for lint, the ORM and `forge db` only:
schema_only_databases = [forge.Database {
    name = "analytics"
    migrations = forge.DatabaseMigrations {dir = "analytics/migrations", driver = "goose"}
    orm = forge.DatabaseORM {package = "internal/analyticsdb"}
    migration_safety = forge.DatabaseMigrationSafety {destructive_change = "warn"}
}]
```

`forge.ExternalDatabase` takes the same four fields. The rules:

- **A database declares its schema by setting `migrations`.** One without it is
  provisioning-only, as before, and forge reads the project's migrations from
  forge.yaml. `orm` and `migration_safety` need `migrations`.
- **The schema is a project fact.** forge reads EVERY env and unions the
  databases; an env that declares one database differently from another is an
  error. Declare it once in a shared module both envs import.
- **KCL wins over forge.yaml**, and declaring migrations in both
  (`database.migrations` / `migrations_dir` and a KCL `migrations`) is an
  error. forge.yaml's `orm:` and `migration_safety:` still fill what the
  primary database leaves unset. A project with no KCL `migrations` anywhere
  reads forge.yaml exactly as it always did.
- **Names, directories and ORM packages are unique**; paths are
  repository-relative.
- **The primary** is the database named `default`, else the only one. With
  several and none named `default`, `forge generate` refuses (it must know which
  database the services' CRUD wiring uses) and `forge db` needs `--db`.

What reads every database: `forge lint --migration-safety` (and `forge ci
migration-safety`) lints each under its own dials and tool, prefixing findings
with the database's name; `forge db migration|migrate|seed|reset|squash --db
<name>` acts on the one you name; `forge generate` projects an ORM for each
database that names an `orm.package` (entity structs and stores; CRUD wiring,
factories, mocks and auto-seeding stay on the primary — not yet for the others).
The deploy migrate job is declared per database: `db/deploy-migrations`.

## Where the rest lives

| You need… | Load |
|---|---|
| **keeping goose / atlas / flyway / dbmate / golang-migrate / Prisma / Drizzle / Alembic / Django / Rails / Knex / Sequelize / your own command** and your directory (`database.migrations`) | `db/own-migration-tool` |
| birthing one named entity, the birth markers, the proto → SQL column mapping | `db/birth` |
| write policy (ownership, `forge:immutable`, `forge:version`), append-only tables, two FK routes to one parent, CHECKs mirroring a Go set, derived values, status-lifecycle CHECKs | `db/constraints` |
| what the generated ORM does, overriding generated CRUD, where custom queries go | `db/generated-orm` |
| declared row ownership (`forge:owner=`), per-caller scoping of generated CRUD | `db/crud-overrides` |
| which tables get a store, naming, keys | `db/store` |
| destructive changes, `//forge:no-orm`, ORM field types | `db/orm-and-safety` |
| what a migration measurably locks, rewrites and scans on a real postgres (`forge db analyze`), and which captured queries no index serves (`forge db analyze queries`) | `db/analyze` |
| dashboard panels over this database | `db/dashboards` |
| which columns hold personal data (`forge:pii=<kind>`, `forge:public — <reason>`), and building a masked copy of a database into a new one (`forge/pkg/dbmask`) | `db/masking` |
| starting a database (a preview's, say) as a full, masked or schema-only copy of another env's (`spec.branchFrom`), and offering one (`spec.branching`) | `db/branching` |

## Forge-specific rules

- **Draft, then `forge generate` — it is the fast, exact oracle.** Let `forge scaffold entity` write the first-draft migration + proto (or hand-write one), then generate, read the error, fix, repeat. A failing `CREATE TABLE`/`ALTER TABLE`, a missing import, or a List filter naming no real column fails loudly. Don't reverse-engineer forge's `internal/**` or exhaustively plan first.
- **The schema drives the struct, never the reverse.** Need a field on the entity struct? Write the migration that adds the column. Don't hand-edit `gen/` or `internal/db/<entity>_orm.go` — those are the only DB-layer files generate rewrites.
- **Open the serving pool with `serverkit.OpenDB`** (the scaffolded `openDatabase` does), not `sql.Open`. Besides the bounded connect retry, its `pgx` pool rides through a pooler rollout: a statement a draining PgBouncer refused (`FATAL: server shutting down`, 08P01 — it never ran) is run again on another connection, and closing a connection the pooler already dropped is not an error. To reach the `*pgx.Conn` through `sql.Conn.Raw`, assert `interface{ Conn() *pgx.Conn }`, not `*stdlib.Conn`.

See also: `proto` for the wire half (CRUD RPC naming), `architecture` for the naming-conventions table.
<!-- @forge-only:end -->
