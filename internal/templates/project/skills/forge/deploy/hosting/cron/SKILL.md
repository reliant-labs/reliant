---
name: deploy/hosting/cron
description: Hosted cron jobs on Reliant Cloud — a `kind = "cron"` workload as a CronJob in the env's namespace, billed per second of each run, its smallest shape (125m CPU / 512 MiB; the hosted shape band refuses 125m / 128 MiB), a minimal working example, the bounds the control plane holds it to (UTC default, no overlapping runs, run time limit 1h default / 24h max, at most one run a minute), and the per-env switch it needs.
keywords:
  - scheduled job
  - cron job
  - scheduled task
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

## Size: the hosted shape band

Each run's pod is sized like any hosted workload's, on the hosted shape band:
the CPU request is a multiple of 125m, and the memory request is exactly 4 GiB
per vCPU of it. Only requests are judged (they are what is reserved and
billed); a limit left unset equals its request.

| CPU request | Memory request (exactly) |
|---|---|
| 125m (the smallest) | 512 MiB |
| 250m (the default, `resources` omitted) | 1 GiB |
| 375m | 1.5 GiB |
| 500m | 2 GiB |
| 1000m | 4 GiB |

So the smallest hosted cron is **125m / 512 MiB**. A shape off the band, such as
125m / 128 MiB, is refused by `forge env render` and `forge env deploy` before
anything is applied, and the refusal names the conformant `resources` block.
With sidecars the band judges the pod's total (`deploy/hosting/sidecars`).
125m / 128 MiB is the unclaimed (`--claimable`) plan's fixed shape, which runs
no cron.

A run bills per second it holds its requests, so a run that takes 5 seconds at
125m / 512 MiB bills 5 seconds of that, and nothing is billed between runs.

## A minimal hosted cron

One cron, the smallest shape, on Reliant Cloud (in a scaffolded project, declare
the workload in `workloads.k` and bind it `_hosted(wl.<name>)` in the env's
`main.k` instead):

```kcl
import forge
import forge.workloads as fw

_bundle = forge.Bundle {
    project = "nightly"
    control_plane = forge.ControlPlane {}
    workloads = [
        fw.Workload {
            name = "tick"
            kind = "cron"
            image = "docker.io/library/busybox:1.37.0@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"
            command = ["sh", "-c", "echo tick $(date -u +%FT%TZ)"]
            schedule = "*/5 * * * *"
            resources = fw.Resources {
                cpuRequestMillicores = 125
                memoryRequestBytes = forge.mib(512)
            }
            runtime = forge.OnHosted {}
        }
    ]
}
output = forge.render(_bundle)
```

`forge env deploy <env>` ships it; `forge obs logs <env>` shows each run's
output and `forge obs workloads <env> --jobs all` its runs.

## The per-env switch

**Hosted cron needs a control plane that admits it.** It is switched on per
env; Reliant's production hosting has it on. A control plane that has not
switched it on refuses a deploy with a hosted cron before anything is applied,
naming the reason (an older control plane says `cron is not available on
hosted until metering covers it`). There, bind the cron `_on_cluster`, or run
the schedule as a cron worker (`forge scaffold worker <name> --kind cron`),
which is a worker running its own scheduler inside `_api` and runs hosted
everywhere. An unclaimed (`--claimable`) deploy runs no `kind = "cron"`
workload.

For when a cron worker (forge's in-process scheduler) fits better than a
CronJob, load `workers` ("Choosing: a cron worker or a `kind = "cron"`
workload").
