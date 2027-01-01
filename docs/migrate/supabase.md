# Supabase and forge

You have an app on Supabase: Postgres with Row Level Security, Supabase Auth,
Storage, maybe Edge Functions and pg_cron. forge works with it two ways, and
neither is a lesser one.

- **Keep Supabase.** forge wraps the project you have: migration-safety
  checks before `supabase db push`, a release record and a health verdict per
  deploy, telemetry from Edge Functions, and forge shipping the functions
  through the `forge.platforms.supabase` preset. Nothing moves. Rungs 2 and 3
  of the adoption ladder; the playbook is `forge skill load adopt/supabase`.
- **Import it.** `forge project import supabase` moves the schema, the data,
  the users, the files and the access rules into a forge project, and
  writes a report of what is left for a person (or an agent) to finish.
  Rung 6.

|                                | Keep Supabase                       | Import                                                               |
| ------------------------------ | ----------------------------------- | -------------------------------------------------------------------- |
| Postgres, Auth, Storage run on | Supabase                            | forge: managed Postgres, managed identity, `forge.Bucket`            |
| Row access                     | RLS policies in SQL                 | `forge:owner=` declared on the table, enforced by the generated CRUD |
| Edge Functions                 | shipped by forge through the preset | kept on Supabase, or stubbed as Go handlers to port                  |
| Realtime                       | Supabase's                          | not yet in forge                                                     |
| What it takes                  | an afternoon                        | a migration project; the report sizes it                             |

Pick **keep** when Realtime or Supabase Auth's providers carry the app, or
when it only needs releases and gates. Pick **import** when the app is
outgrowing SQL policies and Edge Functions, or should run on one platform.

## Importing

Run it inside a forge project (`forge project new <name>` first). The
command reads the Supabase project's Postgres, and the Storage API for the
files' bytes. Credentials come from the environment, never from a flag:

```bash
export SUPABASE_DB_URL='postgres://postgres:<password>@db.<ref>.supabase.co:5432/postgres'
forge project import supabase --plan       # reads the catalog, writes nothing, needs no docker
forge project import supabase --dry-run    # runs pg_dump and every translation, writes nothing
export SUPABASE_URL=https://<ref>.supabase.co
export SUPABASE_SERVICE_ROLE_KEY=<service role key>
forge project import supabase              # writes
```

Use the direct or session-mode connection string: the transaction pooler
cannot run pg_dump. pg_dump and psql run in a `postgres:<major>-alpine`
container that matches the server, so docker is required past `--plan`.

### What moves

| Supabase                        | forge                                                                                                                                                                                                                                                                                                                                   |
| ------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `public` and your other schemas | `db/migrations/<v>_supabase_baseline.up.sql`, pg_dump's schema with what only Supabase can run removed: RLS policies and switches, foreign keys into `auth.users`, `DEFAULT auth.uid()`, views over `auth.*`, the realtime publication. Extensions you use from the `extensions` schema (`uuid-ossp`, `pg_trgm`, …) are recreated there |
| RLS policies                    | `db/migrations/<v+1>_supabase_row_access.up.sql`, see below                                                                                                                                                                                                                                                                             |
| rows                            | `.forge/import/supabase/data.sql`; `--data-dsn` loads them                                                                                                                                                                                                                                                                              |
| `auth.users`                    | `.forge/import/supabase/users.jsonl`, the file `forge cloud identity import` reads: each user keeps its id, its bcrypt hash (nobody resets a password), its confirmed flag and its GitHub/Google links                                                                                                                                  |
| Storage                         | each bucket mapped to a valid `forge.Bucket` name; the objects under `.forge/import/supabase/storage/`; `--upload-endpoint` puts them into S3-compatible buckets                                                                                                                                                                        |
| Edge Functions                  | `--functions keep` (default): the preset's KCL in the report. `--functions port --service <svc>`: a stub per function, mounted at `/functions/v1/<name>`                                                                                                                                                                                |
| everything                      | `docs/import/supabase.md`: what moved, what is left and why, the commands that verify it                                                                                                                                                                                                                                                |

The files under `.forge/import/supabase/` hold customer rows and password
hashes. `.forge/` is gitignored and they are written with mode 0600; delete
them once the cut-over is done. On Windows they are limited to your account,
SYSTEM and Administrators instead. A drive that holds no access rights (FAT,
some network shares) cannot do that, and the command says so.

User ids do not change. The identity import creates every account with its
Supabase id, which becomes the `sub` of its tokens, so every `user_id` column
still names the right person. That is why the foreign keys into `auth.users`
can simply go.

Left out of the users file, each listed in the report with its reason:
phone-only users (the identity signs in by address), anonymous users, SAML
SSO users, deleted users and banned ones.

### Row Level Security

forge declares row ownership on the table, and the generated CRUD scopes every
read and write to the caller. The import translates the policies that say
exactly that:

| Policy (as `pg_policies` shows it)                                                                                             | Becomes                                                              |
| ------------------------------------------------------------------------------------------------------------------------------ | -------------------------------------------------------------------- |
| every policy is `auth.uid() = user_id` (`(SELECT auth.uid())` and casts included)                                              | `forge:owner=user_id`                                                |
| `EXISTS (SELECT 1 FROM projects p WHERE p.id = tasks.project_id AND p.owner_id = auth.uid())`, with `project_id` a foreign key | `forge:owner=project_id>owner_id`                                    |
| only `FOR SELECT USING (true)`                                                                                                 | `forge:public`                                                       |
| RLS on with no policy                                                                                                          | unresolved; no scope exemption (hand-port denial before client CRUD) |
| anything else                                                                                                                  | listed verbatim in the report to port by hand                        |

A table with RLS off gets no marker; forge's `crud-table-unowned` lint asks
who owns it.

### Verify

```bash
forge generate                     # applies the migrations to a throwaway postgres: the baseline builds
forge lint --migration-safety
forge project import supabase --force --data-dsn postgres://…/app_dev   # migrates that database, loads the rows
forge cloud identity import dev --file .forge/import/supabase/users.jsonl
```

`--data-dsn` migrates the target with forge's migrator and loads into empty
tables only. Re-running the import refuses to overwrite an earlier one;
`--force` rewrites it under the same migration versions.

### What is left

The report's "Left to do" table is the rest of the project: policies that do
not map onto one owner, functions that call `auth.*`, the trigger that
created a profile on sign-up, Storage policies, pg_cron jobs, Edge Functions
that call Supabase themselves, realtime tables. `forge skill load
migration/supabase` walks an agent through each kind; Reliant's Move to Forge
workflow can drive it.

Not done by the import today: uploading objects straight into a bucket hosted
on Reliant Cloud (only a hosted workload reaches one; upload to MinIO or an
S3 bucket you run), loading rows into a hosted database from your machine,
MFA factors, and Realtime.
