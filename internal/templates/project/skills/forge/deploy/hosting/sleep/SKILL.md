---
name: deploy/hosting/sleep
description: Where the control-plane sleep switches are enabled on Reliant Cloud, services and workers of a free env (an unclaimed --claimable deploy, or an org with no paid plan) scale to zero after 15 idle minutes and wake on the next request (held up to 25s, then a retry page); a paid env opts in with `sleep = forge.Sleep {}` on its Bundle, which `forge env deploy` converges (single-replica services without autoscale sleep). A managed database sleeps when every app that uses it does, or nothing connected for its idle window, and wakes first, in about a minute (an API request is held up to 60s, a browser gets the retry page after 3s; forge db query retries for 90s). What wakes each, what never sleeps, backups and billing while asleep, what a deploy does, and what is not offered yet. Still rolling out; otherwise envs keep running.
---

# Env sleep (where enabled)

**This is rolling out behind control-plane switches.** A control plane that has
not switched them on keeps envs running as before. App sleep and database sleep
are separate switches, each enabled per control plane (and at first only for
some organizations): an env may have its apps sleep while its database stays
up. The behavior below applies only where the switch is on.

Where enabled, a free env on Reliant Cloud sleeps after **15 minutes with no
request** to any host of the env. Its services and workers go to zero replicas
together, so an idle free env holds no compute. The next request to any of its
hosts wakes the whole env, so an internal service the front calls is up as well.

Check `forge env status <env>`: a sleeping workload or database reports
`suspended` with reason `sleeping`. Never promise a user a sleep or a wake time
you have not seen.

## Who sleeps

| Sleeps | Does not sleep |
|---|---|
| every service and worker of a free env: an unclaimed `--claimable` deploy, or an org with no paid plan | a paid env's workloads, unless the env opts in (below) |
| in a paid env that declares `sleep = forge.Sleep {}`: each service on `forge.OnHosted` with no `autoscale` block and one replica | in that env: workers, autoscaled services, services with more than one replica |
| a managed database (`forge.ManagedDatabase`), by the rules below | cron jobs and jobs (they are pods only while a run is going) |
| | a static site (it is files on a CDN, with no pod) |

A new `--claimable` deploy never starts asleep. An unclaimed env still expires
on its own 72-hour clock, asleep or not, and a sleeping unclaimed deploy still
counts toward the platform's cap on unclaimed deploys.

## What wakes it, and what does not

- A **request** to any host of the env, including a custom domain: the hosted
  proxy holds it for up to **25 seconds** while the workloads start, then
  forwards it once, so the visitor sees one slow request. If the app is not up
  in time, a browser gets a "waking up" page that refreshes itself and anything
  else a `503` with `Retry-After: 5`: a client should retry. When the env's
  database sleeps too, the holds differ (below).
- A **deploy** wakes the env, and a release judged right after it
  (`forge obs check <env> --wait`) is judged normally.
- The platform's **uptime and release-health probes do not wake it, do not
  count as traffic and do not report it down.** A sleeping env raises no
  uptime alert, and no alert for a service that is silent because it sleeps.
  Crash-loop and image-pull failures during a wake still alert.
- Resuming from a billing lapse never leaves an env asleep, and a wake never
  lifts a lapse.

The cold start is a pod start on the sandboxed pool, and the platform keeps
`imagePullPolicy: Always`, so it includes an image pull. Time to ready is the
app's own startup plus that; it is not counted against the app's latency in
`obs` (the held time is measured from the moment the backend is ready).

## Databases sleep when their apps do

A managed database (`forge.ManagedDatabase`, CloudNativePG on hosting) is
hibernated: its instances stop and its volumes are kept. Its **consumers** are
the workloads of its env whose env (sidecars included) names it with
`forge.DatabaseRef`. Where database sleep is enabled, a sweep each minute puts
a database to sleep when:

- **(a) every app that uses it is asleep.** Every service and worker consumer
  is asleep and scaled to zero (or it has none), and the database has no client
  connection at that moment; or
- **(b) nothing used it for its idle window** (15 minutes on a free env): no
  client connection for the whole window, while none of its services or
  workers is awake. This covers a database only cron jobs or jobs use, and one
  whose app was removed or not deployed yet.

A database never sleeps under an **awake** service or worker, even one holding
no connection: nothing in front of Postgres wakes it when an app dials it, so
that app's next query would fail.

On a free env both rules apply, with a 15-minute window. A paid env's database
sleeps only under the env's sleep opt-in (`sleep = forge.Sleep {}`, below):
both rules, with the env's `idle` window, where database sleep is enabled too.

### Never asleep

The platform refuses to put a database to sleep while any of these holds, and
leaves it running:

- a restore into it is in flight, or a restored copy still reads its source;
- a retained database is being claimed or adopted;
- its env is being moved, or its declaration is converging or being deleted;
- backups are on and its first base backup has not completed, or WAL archiving
  is not healthy;
- a cron job that uses it fires within 5 minutes, or a job that uses it has a
  pod running;
- someone read it from the data browser or `forge db query` within its idle
  window.

A database held for another reason (its env stopped by its owner, billing, an
expired unclaimed deploy) is **held**, not asleep: nothing wakes it until that
hold ends, and `forge env status` shows that reason, not `sleeping`.

### Wake: the database first, then its apps

A sleeping database is woken by:

- a **visit** to its env (the env wakes, its database first), a deploy, or
  "Wake now" in the console;
- an app that uses it starting (a deploy, a migration job);
- a **query**: the data browser or `forge db query` (below);
- a **cron job** that uses it: the platform wakes the database 5 minutes before
  each run, so a cron that runs more often than the idle window keeps it awake.
  A job started by hand while it sleeps wakes it too; its retries
  (`backoffLimit`) cover the wait.

The order is enforced, never timed: an app that uses a sleeping database is
held at zero replicas, reported as waiting for its database
(`WaitingForDatabase`), until the database's primary accepts connections; then
it starts. It never crash-loops on a database that is not up yet.

**How long.** The database wake measured on k3d (runc, local storage) is about
**30 to 60 seconds** to the app's first answer; read it as a lower bound for
hosting, not a promise. With a sleeping database, the proxy holds a visit
differently:

- an **API request** (no `Accept: text/html`: a `fetch()`, a webhook, a CLI) is
  held for up to **60 seconds** while the database and then the app start, and
  is answered by the app itself; past that it gets the `503` with
  `Retry-After`;
- a **browser** is held for **3 seconds**, then gets the "waking up, about a
  minute" page, which reloads itself until the app answers.

A webhook sender must tolerate a response that takes up to a minute, or retry
on a `503`.

### Queries wake it: the data browser and `forge db query`

- `forge db query <env>` against a sleeping database wakes it and **retries by
  itself for up to 90 seconds**, saying so on stderr ("the database is asleep
  and is waking up; retrying…"); each attempt is audited, and nothing ran in
  the refused ones. Past 90 seconds it exits with the control plane's
  `Unavailable` answer, reason `database_waking`: run it again. An older forge
  prints that answer at once; run it again in a minute.
- Opening the console's data browser can wake it too. The console retries an
  unavailable read once; if the database is still waking, it shows an error.
  Wait for the database to wake, then click **Try again**.
- A database that is **held** answers `database_held` (`FailedPrecondition`):
  nothing is woken, and retrying does not help until the hold ends.
- Database dashboard panels never wake a database: they show it asleep.

### Backups and billing while asleep

- A sleeping database writes nothing, so there is no WAL to archive. Its
  scheduled backups pause while it sleeps; on waking, a database whose newest
  base backup is older than 24 hours takes one about 10 minutes after the
  wake. Retention pruning pauses too, so backups are kept longer, never
  fewer. Restores work from the backups it has.
- Asleep, a database bills **no compute**; its **storage keeps billing** (the
  volumes are kept), and so do its backups' bytes.
- The backup and disk alerts do not fire for a database because it sleeps.

## Writing an app that sleeps well

- Keep startup short and the `/readyz` probe honest: a wake ends when it passes.
- Do not rely on in-memory state or an in-process scheduler (`--kind cron`
  worker, a timer): both stop while asleep. Use a `kind = "cron"` workload
  (`deploy/hosting/cron`) for scheduled work.
- A webhook or a callback sent to a sleeping host wakes it like any request, so
  the sender must tolerate a response that takes up to 25 seconds, or up to a
  minute when the database sleeps too.
- Connect to the database at startup and retry a dropped connection: a
  database does not sleep under an awake app, but a pool should still survive a
  restart.

## Opt a paid env in

A paid env sleeps when it declares so on its Bundle, in
`deploy/kcl/<env>/main.k`:

```kcl
output = forge.render(forge.Bundle {
    project = "shop"
    sleep = forge.Sleep {}                 # after 15 idle minutes
    # sleep = forge.Sleep {idle = "1h"}    # whole minutes or hours, 5m to 168h
    # sleep = forge.Sleep {enabled = False}  # off, whatever was set elsewhere
    workloads = [...]
})
```

- `forge env deploy <env>` converges the environment's sleep setting to the
  declaration (it prints `sleep: on, after 15m0s idle` when it changes it).
  The setting is the env's, not a release's: a rollback does not undo it.
- **Not declaring `sleep` leaves the setting as it is.** It may have been
  turned on in the console or through the API; an older checkout never turns
  it off. To turn it off from the checkout, declare `enabled = False`.
- What sleeps: each service bound to `forge.OnHosted` with no `autoscale`
  block and one replica, together, after `idle` with no request to any host of
  the env. Workers, autoscaled services and services with more replicas stay
  up, and nothing bound to a cluster you run sleeps. Where database sleep is
  enabled, the env's managed databases sleep by both rules above, with the
  env's `idle` window.
- The control plane must advertise `sleeps-environments`: an older one, or
  one where sleep is not switched on for your organization, refuses the
  deploy before anything is written, naming it. Remove `sleep` until it does;
  the env keeps running meanwhile.
- Asleep, an env bills no compute for what sleeps; volumes and databases'
  storage keep billing.

## Not offered yet

None of these is declarable or advertised today; do not tell a user they work.
They are designed in `docs/proposals/autoscaling.md` (section 10) and arrive
behind their own control-plane capability, which `forge env deploy` checks:

- a paid workload opting in on its own with `autoscale.minReplicas = 0` and
  `idleSeconds` (the env-wide opt-in above is what exists);
- a worker scaling to zero on a key-value-store queue (`scaleOn`, upstream KEDA);
- key-value store sleep (a `cache` store would lose its contents; a `durable`
  one keeps them).

Related: `deploy/hosting` (`--claimable`, what hosting provides),
`deploy/autoscale` (replica ranges: minimum 1), `deploy/hosting/cron`,
`db/query` (`forge db query`).
