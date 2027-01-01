---
name: db/backups
description: Backups and point-in-time restore of a hosted managed Postgres — every Reliant Cloud database archives its WAL continuously and takes a daily base backup with nothing to set up; `forge db backups <env>` shows the backups, their health and the window a restore can reach; `forge db restore <env> --to <time>` declares a NEW database restored to that moment beside the source (never overwriting it), and `--adopt` takes over a copy restored in the web app.
keywords:
  - backups
  - backup
  - database backup
  - restore database
  - restore a backup
  - point in time recovery
  - point-in-time restore
  - pitr
  - disaster recovery
---

# Database backups and restore

**Asked to back up a hosted database or set up backups? They already run; do not
add a pg_dump cron job.** A managed database on Reliant Cloud archives its WAL
continuously and takes a daily base backup to object storage. A free
(claimable) database has none, and a new one has none until its first base
backup completes.

```bash
forge db backups prod                          # base backups, next scheduled, retention, WAL health, restorable window
forge db backups prod --database shop --json
forge db restore prod --to 2026-11-20T15:02:00Z --dry-run   # print the KCL edit, write nothing
forge db restore prod --to 2026-11-20T15:02:00Z --as shop-before-inc12
forge db restore prod --adopt <restore-id> --repoint   # take over a copy restored in the web app, and switch the app to it
```

A restore is a declaration: `forge db restore` writes a new
`forge.ManagedDatabase` with `spec.restore = forge.DatabaseRestore {
sourceDatabase, pointInTime }` beside the source in `deploy/kcl/<env>/main.k`,
and the next `forge env deploy <env>` creates it from the newest base backup
before `--to`, replaying archived changes up to that moment. The source is
never touched, so a mistaken restore cannot make things worse. Check the rows
with `forge db query <env> "<sql>" --database <name>` (`db/query`), then point
the app at the restored database.

`--to` is checked against the window `forge db backups` reports (7 days by
default) and warned about outside it. A copy restored in the web app is
discarded 14 days after it is ready unless adopted.

**The window runs on while the database is stopped** (`forge env stop`). No
backups are taken then, and restore points older than the window are deleted
when it starts again: after a stop longer than the window, only the last base
backup before the stop and the changes after it are left. If an earlier state
may be needed, restore it before the stop.

## A cluster you run

Nothing is backed up until the database says where to. The cluster needs the
CloudNativePG operator and its Barman Cloud plugin.

```kcl
forge.ManagedDatabase {
    name = "shop"
    spec = {backup = {retentionDays = 14}}      # default 7
    backups = forge.DatabaseBackups {
        destination = "gs://acme-db-backups/prod"
    }
}
```

A `gs://` destination signs in with the cluster's workload identity: grant the
ServiceAccount named after the database write access to the bucket. An `s3://`
one names a Secret (`credentials_secret`). Give each env its own destination.
`forge db backups` and `forge db restore` read Reliant Cloud only: here, read
`kubectl get backups.postgresql.cnpg.io`, and restore by declaring a database
with `spec.restore` and the same `backups.destination`.

A dev database is not restored this way: repair or reset it (`db/recovery`).
Full detail, including the `--json` fields: the `db` skill, "Forge DB
commands", and `forge db restore --help`.
