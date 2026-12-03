---
name: deploy/hosting/cron
description: Hosted cron jobs on Reliant Cloud — a `kind = "cron"` workload as a CronJob in the env's namespace, billed per second of each run, the bounds the control plane holds it to (UTC default, no overlapping runs, run time limit 1h default / 24h max, at most one run a minute), and the per-env switch it needs.
---

# Hosted cron jobs

A `kind = "cron"` workload runs hosted as a Kubernetes CronJob in the env's own
namespace: each run is a pod of its own, with the hosted pod contract every
workload gets, billed per second it holds its requests at the usual compute
rates, and nothing between runs. The env binds it `_hosted(wl.<name>)` like any
other kind; dev runs it on the local k3d cluster (`_on_k3d`). forge renders the
CronJob from your declaration; the control plane holds it to these bounds:

| Field | Unset on Reliant Cloud | Bound |
|---|---|---|
| `schedule` | (required) | five-field cron or a macro (`@hourly`, `@daily`, …): at most one run a minute |
| `timeZone` | `Etc/UTC` | any IANA zone, never `Local` |
| `concurrencyPolicy` | `Forbid` (a tick is skipped while a run is still going) | `Replace` is kept; `Allow` (overlapping runs) is refused |
| `startingDeadlineSeconds` | 300 | held to 10-3600, so a resume after an outage or a billing lapse starts at most one catch-up run |
| `activeDeadlineSeconds` (one run's time limit) | 1 hour | 24 hours at most. It counts from the Job's start, so it includes time Pending (a node scale-up, the image pull) |
| `successfulJobsHistoryLimit` / `failedJobsHistoryLimit` | 3 / 2 | at least 3 / 2 |
| `ttlSecondsAfterFinished` | none | at least 600 |

These are Reliant Cloud's bounds only: on a cluster you operate (`_on_cluster`,
`_on_k3d`) forge renders exactly what you declared, and Kubernetes' own
defaults apply to the rest.

**Hosted cron needs a control plane that admits it.** It is switched on per
env, and Reliant's production hosting has not switched it on yet. Until it has,
a deploy with a hosted cron is refused before anything is applied, naming the
reason (an older control plane says `cron is not available on hosted until
metering covers it`). Meanwhile, bind the cron `_on_cluster`, or run the
schedule as a cron worker (`forge scaffold worker <name> --kind cron`), which
is a worker running its own scheduler inside `_api` and runs hosted
everywhere. An unclaimed (`--claimable`) deploy runs no `kind = "cron"`
workload.

For when a cron worker (forge's in-process scheduler) fits better than a
CronJob, load `workers` ("Choosing: a cron worker or a `kind = "cron"`
workload").
