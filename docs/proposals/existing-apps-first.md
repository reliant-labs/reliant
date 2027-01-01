# Existing apps first: bringing teams that already have a product

**Status:** proposed, 2026-12-14. Owner decisions in section 6. Slice 1 is
implemented beside this proposal (`database.migrations.tool` presets).
**Related:** `adopt` skill, `keep-your-migration-tool`,
`monitoring-any-language`, `record-deploys`, `external-deploy-tooling`
benefits; `internal/cli/new_app_detect.go` (in-place adoption);
`docs/proposals/nextjs-server-rendering.md`.

## The problem

Most teams that could pay us already have a product: a Node, Python, Rails or
Next.js app, a Postgres on RDS, Supabase, Neon or Heroku, and a deploy
pipeline. If forge and Reliant Cloud only make sense for a new Go project, our
market is the teams starting today, and that is too small.

Forge already has most of the pieces for existing apps (27 benefits work in
any repo with no `forge.yaml`; `forge project new --in-place` adopts a
Dockerfile app and detects its migration command). The gaps are the steps a
real migration takes, in the order a team takes them:

| Step a team takes                                           | Today                                                           | Gap                                                                                                                                      |
| ----------------------------------------------------------- | --------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- |
| 1. See its errors and deploy regressions                    | `OTEL_*` variables, `forge obs`, `forge release record`         | None. Under-advertised                                                                                                                   |
| 2. Lint and analyze its migrations                          | goose, atlas, flyway, dbmate, golang-migrate, or `tool: custom` | **Prisma, Drizzle, Alembic, Django, Rails, Knex and Sequelize, which most non-Go teams use, are not first-class**                        |
| 3. Move compute, keep the database                          | Deploy the Dockerfile as a hosted workload                      | **A hosted workload cannot reach an outside Postgres** (outbound is TCP 80/443 only)                                                     |
| 4. Move the database                                        | Managed Postgres exists                                         | **No import**: nothing copies an existing database into managed Postgres, and the managed database is unreachable from outside by design |
| 5. Keep a Next.js server                                    | `output: standalone` as a workload                              | No site-with-server shape (see the SSR proposal)                                                                                         |
| 6. Write new services in forge-native Go beside the old app | Works                                                           | None                                                                                                                                     |

Steps 3 and 4 are the blockers: a team cannot move its app to Reliant Cloud
without either keeping its database where it is (blocked by egress) or moving
it (no import).

## 1. First-class migration tools for non-Go stacks (implemented)

`database.migrations.tool` gains `prisma`, `drizzle`, `alembic`, `django`,
`rails`, `knex` and `sequelize`. Each has what the existing tools have:

- **A preset** apply and status command (`npx prisma migrate deploy`,
  `alembic upgrade head`, `python manage.py migrate`, `bin/rails db:migrate`,
  …), run with `DATABASE_URL` set, so the shadow database, `forge db migrate
up` and deploy-time migrations use the team's own tool unchanged.
- **A ledger reader** for the tool's history table (`_prisma_migrations`,
  `drizzle.__drizzle_migrations`, `alembic_version`, `django_migrations`,
  `schema_migrations`, `knex_migrations`, `SequelizeMeta`), so forge can tell
  "fully migrated" from "behind" and refuses to seed or deploy against a
  database the tool says is behind or failed part-way.
- **Lint where the migrations are SQL.** Prisma's `migration.sql` files and
  Drizzle's `.sql` files get the SQL-text safety rules (destructive change,
  unsafe NOT NULL, volatile default, blocking index build). Python, Ruby and
  JavaScript migrations are not SQL, and the result says the SQL rules were
  skipped rather than passing silently. **Follow-up:** `forge db analyze`
  measures locks and rewrites by applying forge-migrator files statement by
  statement, and refuses another tool today. Extending it to apply a pending
  migration with the team's own tool on a scratch copy and observe the locks
  it takes (`pg_locks` sampled during the apply) closes the gap for Python,
  Ruby and JavaScript migrations.
- **A default directory** per tool (`prisma/migrations`, `drizzle`,
  `alembic/versions`, `db/migrate`, `migrations`), and for Django, whose
  migrations live in every app, a digest of every `*/migrations/*.py` so the
  shadow schema is rebuilt when any app's migrations change.

## 2. Declared egress for hosted workloads (platform)

A workload declares the outside hosts and ports it must reach:

```python
api = fw.Workload {
    ...
    egress = [forge.Egress {host = "db.abcd.supabase.co", port = 5432, reason = "existing database until import"}]
}
```

- Recorded in the release, so a rollback cannot open or close it silently,
  and shown in the console and `forge env shape`.
- Enforced by the platform per environment (an egress proxy or FQDN network
  policy: a DNS-name policy, never a CIDR the tenant chooses), never by the
  tenant pod.
- Refused for private, link-local and cluster addresses (the SSRF rules the
  uptime prober already applies), and for unclaimed deploys.
- Default alert when a declared host stops resolving.

This is the step that lets a team move compute first and data second, which is
how most migrations are actually done.

## 3. Database import into managed Postgres (platform + forge)

```bash
forge db import prod --from "$SOURCE_DATABASE_URL"            # dump and restore, with downtime
forge db import prod --from "$SOURCE_DATABASE_URL" --replicate # logical replication, cut over when caught up
```

- Runs **platform-side**, as a job in the environment's namespace with
  egress to the source host only, so the source credential never sits on a
  laptop and the managed database stays unreachable from outside.
- `--replicate` subscribes the managed database to a publication on the
  source (RDS, Supabase, Neon and Cloud SQL all support logical replication),
  reports lag, and `forge db import prod --cutover` stops the subscription
  when the team has stopped writes, so downtime is seconds, not the length of
  a dump.
- The source credential is a write-only hosted secret, deleted when the
  import finishes.
- Verified: row counts per table and the migration tool's ledger compared
  between source and target before `--cutover` succeeds.

## 4. Say it

The positioning is "keep your app, add forge", not "rewrite in Go":

- The README, the landing page and `compare` lead with the any-repo steps
  (monitoring, release records, migration safety) before codegen.
- A docs page, **Forge without Go**, lists every benefit a non-Go app gets,
  rendered from the benefits registry (`scope: any` plus the hosting
  benefits a Dockerfile workload gets), so it cannot drift.
- One guide per stack (Next.js + Prisma, Django, Rails, FastAPI + Alembic)
  that goes from the existing repo to a hosted deploy with its data imported,
  each run end to end in CI against a real sample app.
- The `codegen-is-go` limit now leads with what a non-Go backend gets.

## 5. Order

1. Migration tool presets (done with this proposal).
2. Forge without Go page and README/landing copy (small, high leverage).
3. Declared egress (unblocks step 3 for every existing team).
4. `forge db import`, dump and restore first, then `--replicate`.
5. SSR option A, then B (see that proposal).
6. Per-stack guides, each with an end-to-end test.

## 6. Owner decisions

1. The order above (recommended), or egress before the marketing copy.
2. Egress enforcement: an egress proxy we operate (recommended: one place to
   log and meter, works with any CNI) or FQDN network policies.
3. Import: build `--replicate` in the first version, or ship dump and restore
   first (recommended: dump and restore first; most early customers have
   small databases).
