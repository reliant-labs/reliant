---
name: deploy/hosting/sleep
description: Where the control-plane sleep switch is enabled on Reliant hosting, services and workers of a free env (an unclaimed --claimable deploy, or an org with no paid plan) scale to zero after 15 idle minutes and wake on the next request (held up to 25s, then a retry page); what wakes it, what does not (probes), what a deploy does, and what is not offered (paid opt-in minReplicas = 0, queue-scaled workers, database sleep) yet. Still rolling out; otherwise free envs keep running.
---

# Free env sleep (where enabled)

**This is rolling out behind a control-plane switch.** A control plane that has
not switched it on keeps free envs running as before. The sleep and wake behavior
below applies only where that switch is enabled.

Where enabled, a free env on Reliant hosting sleeps after **15 minutes with no
request** to any host of the env. Its services and workers go to zero replicas
together, so an idle free env holds no compute. The next request to any of its
hosts wakes the whole env, so an internal service the front calls is up as well.

Check `forge env status <env>`: a sleeping workload reports `suspended` with
reason `sleeping`. Never promise a user a sleep or a wake time you have not seen.

## Who sleeps

| Sleeps | Does not sleep |
|---|---|
| every service and worker of a free env: an unclaimed `--claimable` deploy, or an org with no paid plan | a paid env's workloads |
| | cron jobs and jobs (they are pods only while a run is going) |
| | a static site (it is files on a CDN, with no pod) |

A new `--claimable` deploy never starts asleep. An unclaimed env still expires
on its own 72-hour clock, asleep or not.

## What wakes it, and what does not

- A **request** to any host of the env, including a custom domain: the hosted
  proxy holds it for up to **25 seconds** while the workloads start, then
  forwards it once, so the visitor sees one slow request. If the app is not up
  in time, a browser gets a "waking up" page that refreshes itself and anything
  else a `503` with `Retry-After: 5`: a client should retry.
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

## Writing an app that sleeps well

- Keep startup short and the `/readyz` probe honest: a wake ends when it passes.
- Do not rely on in-memory state or an in-process scheduler (`--kind cron`
  worker, a timer): both stop while asleep. Use a `kind = "cron"` workload
  (`deploy/hosting/cron`) for scheduled work.
- A webhook or a callback sent to a sleeping host wakes it like any request, so
  the sender must tolerate a response that takes up to 25 seconds.

## Not offered yet

None of these is declarable or advertised today; do not tell a user they work.
They are designed in `docs/proposals/autoscaling.md` (section 10) and arrive
behind their own control-plane capability, which `forge env deploy` checks:

- a paid workload opting in with `autoscale.minReplicas = 0` and `idleSeconds`;
- a worker scaling to zero on a key-value-store queue (`scaleOn`, upstream KEDA);
- database and key-value store hibernation after 3 idle days in a free env.

Related: `deploy/hosting` (`--claimable`, what hosting provides),
`deploy/autoscale` (replica ranges: minimum 1), `deploy/hosting/cron`.
