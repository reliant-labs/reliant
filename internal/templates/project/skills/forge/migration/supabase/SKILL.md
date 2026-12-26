---
name: migration/supabase
description: Supabase to forge, both ways — keep Supabase and add forge's releases, gates and telemetry around it (adopt/supabase, rungs 2–3), or import the project and leave it (`forge project import supabase`, rung 6) — schema and data into forge migrations, Auth users with their bcrypt hashes and GitHub/Google links into the managed identity, Storage buckets and objects into forge.Bucket, RLS translated to declared row ownership (forge:owner=), Edge Functions kept on Supabase or stubbed as handlers; --plan and --dry-run first, then the report's list of what is left and how an agent finishes each item.
emit: both
applies: any
---

# Supabase: keep it, or import it

Two paths, both supported. Pick by what the app needs Supabase for.

| | Keep Supabase (rungs 2–3) | Import (rung 6) |
|---|---|---|
| What moves | nothing: forge wraps the existing project | schema, data, users, files and row access into forge |
| Who runs Postgres, Auth, Storage | Supabase | forge (managed Postgres, managed identity, forge.Bucket) |
| Edge Functions | shipped by forge through `forge.platforms.supabase` | kept on Supabase, or stubbed as Go handlers to port |
| What you gain | release records, gates on migrations and vulnerabilities, telemetry, `obs check` verdicts | one stack: proto APIs, generated CRUD that enforces row ownership, tested handlers, forge's deploys |
| Cost | Supabase stays a second platform | a migration project: the report lists what needs a person |
| Load | `adopt/supabase` | this skill |

Choose **keep** when Realtime, Supabase Auth's providers or a dashboard-driven
team are load-bearing, or when the app is healthy and only needs releases and
gates. Choose **import** when the app is outgrowing RLS-in-SQL and Edge
Functions, or should run on one platform.

## Import: the command does the mechanical part

```bash
# inside a forge project: `forge project new <name>` first
export SUPABASE_DB_URL='postgres://postgres:<pw>@db.<ref>.supabase.co:5432/postgres'  # session mode
forge project import supabase --plan        # catalog reads only; nothing written, no docker
forge project import supabase --dry-run     # pg_dump and every translation; nothing written
export SUPABASE_URL=https://<ref>.supabase.co SUPABASE_SERVICE_ROLE_KEY=<key>   # for Storage bytes
forge project import supabase               # writes; refuses to overwrite an earlier import without --force
```

Credentials come from the environment, never a flag. The transaction pooler
(port 6543) cannot run pg_dump: use the direct or session connection string.

What it writes, and what each piece becomes:

| Supabase | forge | File |
|---|---|---|
| `public` (and every other schema that is not Supabase's) | one baseline migration, pg_dump'd: RLS policies and switches, foreign keys into `auth.users`, `DEFAULT auth.uid()` and the realtime publication removed; extensions used from `extensions` recreated there | `db/migrations/<v>_supabase_baseline.up.sql` |
| RLS policies | declared ownership the generated CRUD enforces | `db/migrations/<v+1>_supabase_row_access.up.sql` |
| rows | a COPY script, loaded by `--data-dsn` | `.forge/import/supabase/data.sql` (private) |
| `auth.users`, `auth.identities` | the identity import file: same user ids, GoTrue's bcrypt hashes, confirmed flags, GitHub/Google links | `.forge/import/supabase/users.jsonl` (private) |
| Storage buckets and objects | forge.Bucket names (S3's rule, at most 40 characters) and the objects' bytes | `.forge/import/supabase/storage/<bucket>/` (private) |
| Edge Functions | `--functions keep` (default): the preset's KCL in the report. `--functions port --service <svc>`: 501 stubs mounted at `/functions/v1/<name>` | `internal/handlers/<svc>/edge_functions.go` |
| everything else | the report: what moved, what is left and why, commands to verify | `docs/import/supabase.md` |

Private files hold customer rows and password hashes: `.forge/` is
gitignored and they are written 0600. Delete them after the cut-over.

**User ids are kept.** The identity import creates each account with its
Supabase id, which becomes the token's `sub`, so every `user_id` column keeps
pointing at the right person and the foreign keys into `auth.users` can go.

### RLS → row ownership

| Policy shape (as pg_policies shows it) | Becomes |
|---|---|
| every policy `auth.uid() = col` (or `(SELECT auth.uid()) = col`, casts allowed) | `forge:owner=col` |
| `EXISTS (SELECT 1 FROM parent p WHERE p.id = t.fk AND p.owner = auth.uid())`, with `t.fk` a foreign key to `parent.id` | `forge:owner=fk>owner` |
| only `SELECT … USING (true)` | `forge:public` (Supabase let clients do nothing else: declare no client writes) |
| RLS on, no policy | `forge:unscoped` (only the service role reached it) |
| RLS off | no marker: the `crud-table-unowned` lint asks |
| anything else: mixed read/write predicates, `auth.jwt()`, restrictive policies, roles other than anon/authenticated | listed verbatim in the report, no marker |

A `forge:owner=` table needs a `crud.OwnerResolver` provider; `forge
generate` prints it until it exists (`db/crud-overrides`). The user kind is
`claims.UserID`, the kept Supabase id.

### Then

```bash
forge generate                       # applies the migrations to a throwaway postgres; proves the baseline builds
forge lint --migration-safety
forge project import supabase --force --data-dsn postgres://…@localhost:<port>/<db>   # migrates it, loads the rows
forge cloud identity import dev --file .forge/import/supabase/users.jsonl            # rehearse (auth/import-users)
AWS_ACCESS_KEY_ID=… AWS_SECRET_ACCESS_KEY=… \
  forge project import supabase --force --upload-endpoint http://127.0.0.1:<minio port>
```

`--data-dsn` loads into empty tables only. `--upload-endpoint` puts each
object into the bucket of its mapped name and skips one already there with the
same size; declare the buckets in the env first (the report has the KCL).

## The report's list: what an agent finishes

The command never guesses at logic. Each item of "Left to do" in
`docs/import/supabase.md` names the area; work them in this order.

1. **row access** — a hand-port table. Write the predicate into the generated
   ops' seams in `handlers_crud.go`: `op.Filters` for List, the
   `Fetch`/`Persist` options for Get/Update/Delete (`db/crud-overrides`).
   `auth.jwt() ->> 'x'` is a claim on `middleware.GetUser(ctx)`. For the
   "owner writes, published rows readable" shape, scope writes to the owner
   and List/Get to `published OR owner`. Test it: a second user's call must
   get NotFound. A table with RLS off needs a decision, not a translation.
2. **schema** — functions whose bodies call `auth.*`, and statements the
   baseline dropped (a view over `auth.uid()`): rewrite them as handler or
   store code (`internal/db/<entity>_repo_ext.go`), then drop the function
   in a new migration.
3. **auth** — a trigger on `auth.users` (the "create a profile on sign-up"
   trigger) runs nowhere now: create the row where the app first sees a new
   caller. Skipped users (phone-only, anonymous, banned, deleted) keep their
   rows by id; decide per case. Other social providers (Apple, Azure) sign in
   by address after the move.
4. **storage** — a `storage.objects` policy becomes a check before
   `PresignPut`/`PresignGet` in the handler that hands out URLs
   (`storage/blobstore`); `(storage.foldername(name))[1] = auth.uid()::text`
   is a `<user id>/` key prefix, `blobstore.Scoped`. Bucket size and MIME
   limits become `PutOptions.MaxBytes` and a content-type check.
5. **functions** — a kept function that calls Supabase itself reads a
   database that no longer holds the data: port it. A stub's comment lists
   what the original read and imported; `Deno.env.get(X)` becomes a Deps
   field filled from `forge secret`, supabase-js queries become store calls.
6. **jobs** — a pg_cron job becomes a cron worker (`workers`) running the same
   statement; declare a heartbeat for it (`observability/heartbeats`).
7. **realtime** — forge has no realtime subscriptions yet: poll, or a
   server-streaming rpc.

## Rules

- Run `--plan`, then `--dry-run`, before the import. Read the dry run's
  dropped statements: each is in the report with its reason.
- Never commit `.forge/import/supabase/`, and never print `users.jsonl`: it
  holds every account's password hash.
- Re-run with `--force` after the source changed (it rewrites the same
  migration versions). After the migrations reach a shared database, change
  the schema with new migrations instead.
- Keeping Supabase is not a lesser path: `adopt/supabase` gets an existing
  app releases, gates and telemetry in an afternoon.
