---
name: recovery
description: Recover a wedged dev database without hand-editing schema_migrations or dropping it — a migration marked dirty (repair, then forge db migrate force), a version behind disk, stale dev rows (forge db seed reset), and why force never verifies what it asserts.
---

# Recovering a wedged dev database

Never hand-edit `schema_migrations` or `DROP DATABASE` — measured, two runs did exactly that, having missed these commands. Match the symptom:

| Symptom | Do this |
|---|---|
| `migration N failed part-way and is marked dirty` — nothing will migrate until the flag clears, and `forge db migrate up` refuses too | repair the schema, then `forge db migrate force N`, then `forge db migrate up` |
| `applied version N is behind latest on disk M` — nothing is broken | `forge db migrate up` |
| dev rows are stale, wrong, or hand-mangled | `forge db seed reset` |

`forge db migrate force` **asserts** a version is applied without verifying it — forge cannot know how much of the failed migration landed. Inspect with `forge db introspect` and finish or undo the partial migration **first**; forcing past SQL that never ran leaves the schema permanently behind what forge thinks is applied. Use it only for a migration that genuinely failed mid-flight, never to skip one.

**Dirty does not say that nothing was applied.** A run that was killed may have left a statement in postgres that waits for a lock and is applied once it gets it. Before a `force`, wait until that session is gone (`pg_stat_activity`), then look whether N's changes are there. Only a file that is not plain transactional work, one with a `DO` block for example, can be left like this (`db/migration-timeouts`).

Two ways out of a migration N that stopped part-way:

- **Finished it by hand:** `forge db migrate force N` asserts N, then `up` carries on after it.
- **Undid it by hand, so it runs again:** step back to the migration before it, guarded: `forge db migrate force <previous> --stopped-at N`. Under the migration run lock every `up` holds, forge reads the state again and refuses, writing nothing, unless the schema is still dirty at exactly N and `<previous>` is a migration below it. A repair that went stale (someone else already repaired it, and an `up` may have run since) changes nothing, and neither does one whose database session is lost before it writes. Then `forge db migrate up` reruns N. In Go this is `Migrator.ForceStopped(N, previous)`, whose refusal is a `*migratekit.ForceRefusedError`.

`seed reset` fixes *data*, not migration state: on a dirty database it refuses just like `seed apply`. Clear the migration state first.

**Correcting a born schema** (an enum gained a value, a constraint was wrong) is a *migration*, not a recovery: write one and `forge generate`.

**A deployed hosted database** is not recovered with any of these: undo a bad write by restoring to a point in time. `forge db backups <env>` shows the window a restore can reach, and `forge db restore <env> --to <time>` declares a NEW database restored to that moment beside the source (load the `db` skill).
