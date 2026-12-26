---
name: adopt/supabase
description: Adopt forge on a Supabase app (Postgres migrations in supabase/migrations, Auth, Storage, Edge Functions, pg_cron, a frontend) without leaving Supabase — the migration-safety lint on supabase/migrations through a custom migrations hook, telemetry from Edge Functions and from Supabase Log Drains into forge obs init's endpoint, version-only release records after supabase db push and functions deploy, CI gates on obs check and vuln scan, hosting the app server while Supabase stays the database, and forge-native services that accept Supabase's JWTs. Rung by rung, with what each costs.
emit: both
applies: any
---

# Adopt: a Supabase app

The app keeps Supabase: its Postgres, Auth, Storage, Row Level Security and
Edge Functions. forge adds checks, telemetry, deploy history and gates around
it, one rung at a time (`adopt/any-stack` has the ladder). None of it changes
how `supabase db push` or `supabase functions deploy` run.

Survey first: `supabase/migrations/` (files named `<timestamp>_<name>.sql`),
`supabase/functions/` (Deno), `supabase/config.toml`, where the frontend is
hosted, which CI job runs the pushes, and whether the project is on Supabase's
asymmetric JWT signing keys.

## Rung 0: catch dangerous migrations, see errors

**Migration safety (~10 min, no sign-in).** Point forge at the directory:

```yaml
# forge.yaml
name: shop
database:
  migrations:
    dir: supabase/migrations
    tool: custom
    apply: [supabase, db, push, "--remote=${FORGE_DATABASE_URL_NO_PASSWORD}", --yes]
```

```bash
forge lint --migration-safety
```

It flags `DROP COLUMN` and other destructive statements, `ADD COLUMN … NOT
NULL` with no default, `CREATE INDEX CONCURRENTLY` beside other statements,
each at `file:line` with the fix; forge's own file-naming and roll-forward
rules are skipped for a custom tool. Run it in CI before the push step.
`apply` is required by a `custom` tool and runs only when forge migrates
(`forge db migrate up`); the password travels as `PGPASSWORD`, which the
Supabase CLI reads (`db/own-migration-tool`). Two limits: forge's ORM
projection applies the migrations to a plain Postgres, which lacks Supabase's
`auth` and `storage` schemas, so a migration that references `auth.users`
fails there — use the lint lane, not the projection; and `forge db seed`
refuses a custom tool with no `check:`.

**Telemetry (~30–60 min).** Sign in, then:

```bash
forge obs init prod        # writes deploy/envs/prod.yaml, prints the OTEL_* variables once
forge obs status prod      # after traffic: services with a request rate
```

| Source | How it reaches forge |
|---|---|
| Edge Functions | OpenTelemetry from the function itself: `observability/instrument/supabase-edge` |
| Postgres, Auth and Edge Function platform logs | a **Log Drain** (Supabase Pro, Team or Enterprise) of type OTLP, http/protobuf, to the endpoint `obs init` printed, with the header `Authorization: Bearer <token>`. Supabase stamps its own resource attributes, so check what arrived with `forge obs logs prod` before building alerts on it |
| the app server (Next.js, Express, …) | its runtime's guide: `observability/instrument/node`, `…/python`, … |
| a forge-built static frontend | browser telemetry is already wired (`frontend-runtime/telemetry`) |

Store the token as a secret where each source runs (`supabase secrets set`
for functions, the drain's header in the dashboard). Never put it in
`NEXT_PUBLIC_*`, `VITE_*` or any bundle a browser downloads.

**pg_cron.** A failing job's statement error lands in the Postgres logs;
through a drain, check with `forge obs issues prod` that it arrives as an
issue (issues come from records at ERROR or above). A run that never starts
logs nothing: `cron.job_run_details` is the record of every run. Once `forge
env deploy` deploys the env (rung 2), declare a `forge.Heartbeat` per job and
send its check-in from the job itself (`net.http_post` with `pg_net`, which
Supabase has), and `HeartbeatMissed` fires when a run does not happen or
fails (`observability/heartbeats` has the declaration and the SQL).

## Rung 1: record each push

Declare what the pipeline deploys, bound to the external runtime, under the
lines `obs init` wrote:

```yaml
# deploy/envs/prod.yaml (append)
workloads:
  - name: database
    kind: tool
    runtime: {type: external}
  - name: edge-functions
    kind: tool
    runtime: {type: external}
```

Then after the existing steps, with `FORGE_CONTROL_PLANE_TOKEN` (scope
`deploy:write`, minted in the web app's Settings → API tokens) in CI:

```yaml
      - run: forge lint --migration-safety            # before anything changes
      - run: supabase link "$SUPABASE_PROJECT_REF"    # your existing steps, as they are
      - run: supabase db push --remote --yes
      - run: supabase functions deploy
      - run: forge release record --env prod --version "$GITHUB_SHA" --sbom-source .
      - run: forge obs check prod --release "$GITHUB_SHA" --wait
```

Supabase deploys no container images, so the record is **version-only**:
the version labels it, the commit is detected, and `--sbom-source .` records
an SBOM from the tree's lockfiles (`deploy/record`, SBOMs). Set each Edge
Function's `service.version` to the same `$GITHUB_SHA`, or `obs check` cannot
tell the new release's requests from the old. `forge obs changes prod` shows
the marker.

## Rung 2: forge ships the functions, and gates

The Edge Functions become a workload forge builds into a bundle and ships
with `forge.platforms.supabase.Functions` (`deploy/external`, "Platform
presets"): the build tars `supabase/functions` (functions kept elsewhere, such
as `backend/functions`, are copied under `supabase/functions` in the bundle),
and `forge env deploy prod` cuts the release, then runs `supabase functions
deploy` on exactly that bundle, so the release records what shipped. The
preset confirms with `--yes` and speaks Supabase CLI 2 and 3. An env of only
such workloads (functions, an app upload) deploys with no image.

`supabase db push` stays a step of its own, before the functions deploy
(the preset does not migrate). Gate in the pipeline on exit codes:

| Gate | Command | Blocks on |
|---|---|---|
| before the push | `forge lint --migration-safety` | a dangerous migration |
| before the push | `forge vuln scan .` | exit 1: a known-exploited or fixable critical vulnerability in a lockfile |
| after the deploy | `forge obs check prod --release "$V" --wait` | exit 1: a new issue, an error-rate rise; 2 means not proven, never "passed" |

Self-hosted Supabase on a cluster you run is a set of container images: that
is the ordinary rung 2 (`deploy/external`, `deploy/delivery-policy`).

## Rung 3: host the app, keep Supabase

The app server or static frontend moves; Supabase stays the database, Auth
and Storage. `forge project new --in-place --kind app --dry-run` reads the
Dockerfile (`adopt/deploy`); a Vite or Next.js app with no server is a
static site (`deploy/static-site`). Deliver Supabase's connection string and
keys as secrets (`forge.ManagedSecret`, set with `forge secret set`): the
service-role key is server-side only. Delete the generated `migrate` job and
the managed database from the env if the command detected Postgres:
`supabase db push` still owns the schema.

Moving the database itself to forge's managed Postgres means leaving
Supabase Auth, Storage, RLS and Realtime behind: an import, not an adoption
(rung 5).

## Rung 4: forge-native services that trust Supabase Auth

A new Go service built with forge (`adopt/strangler`) can accept the tokens
Supabase issues: set its issuer to `https://<project-ref>.supabase.co/auth/v1`
(`auth/external-provider`, a config change). forge's validator checks
signatures against the issuer's JWKS, published at
`/auth/v1/.well-known/jwks.json` once the project uses **asymmetric JWT
signing keys**; a project still on the legacy shared HS256 secret has no JWKS,
so migrate its signing keys first. Name the provider `supabase` on the auth
chain so sign-in events are labelled. The service owns its own tables;
reading Supabase's goes through Supabase's API or a read-only role.

## Rung 5

A move off Supabase: `forge project import supabase` imports the schema, the
data, the Auth users (password hashes and GitHub/Google links kept), the
Storage objects, and the RLS policies that map onto declared row ownership,
and lists the rest (`migration/supabase`). Rarely worth it while Supabase's
Auth and Storage do the job.

## Where you stand

**What you have now:** dangerous migrations stopped before they reach
Supabase; errors from Edge Functions, Postgres and Auth as issues; a marker
and a verdict per push; an SBOM of what shipped.

**What the next rung adds:** rung 3 hosts the app server with build-once
releases and secrets, while Supabase keeps the data; rung 4 lets new code be
forge-native and still sign users in through Supabase.

**What staying here costs:** forge gates the database push only through
your CI's exit codes, not through promotions it refuses; Log Drains need a
paid Supabase plan.
