---
name: adopt/strangler
description: The strangler path — a new forge-native Go project beside a legacy app it has not replaced yet, in one repo and one deploy/kcl. `forge project new --in-place --beside <dir>` reads the legacy app as --kind app does and declares its Dockerfile or compose workloads beside the Go API (hosted with the env's managed database, dev on the host or through compose), so one `forge env deploy` ships both and services move over one at a time.
emit: both
applies: any
---

# The strangler path: a Go project beside the legacy app

This is Tier 4 of `adopt/deploy` ("Move in") for an app you will replace a
piece at a time, not all at once.

`--kind app` adopts the app alone; `forge scaffold service` cannot run in that
project, which has no Go module. To grow forge-native Go code beside a legacy
app it has not replaced yet, scaffold the Go project and name the legacy app
with `--beside`, a directory inside the project:

```bash
forge project new --in-place --name shop --service orders --beside legacy --dry-run   # the plan, plus what it read in legacy/
forge project new --in-place --name shop --service orders --beside legacy
```

The service scaffold is the usual one (`greenfield`). `--beside legacy` reads
`legacy/` as `--kind app` reads an app (its Dockerfile(s) or compose file,
port, Postgres driver, migration command, credentials), then declares it in
the same project, beside `_api`:

| Where | What it writes |
|---|---|
| `deploy/kcl/workloads.k` | one workload per legacy image, `forge.DockerBuild` from `legacy/Dockerfile` with context `legacy`, a tcp probe (`fw.Probes {tcp = True}`), and its migration job as `<name>-migrate`; each joins `ALL` |
| staging / prod `main.k` | `wl.<name> \| {runtime = forge.OnHosted {}}`, with `DATABASE_URL` from the env's own managed database (`_db`: one database, both apps) and each credential a `forge.ManagedSecret` |
| dev `main.k` | the legacy app's dev command on the host in `legacy/`, with `PORT` (and the dev `DATABASE_URL` when it uses Postgres); or its compose file, every service, when it has one |

Its workloads are named after the directory (`legacy`, or `legacy-<service>`
for several), never `api` or `migrate`, which are the Go project's. What it
cannot bind it prints, with the line to add. Then the loop is one project's:
`forge env up dev` runs both, `forge env deploy staging` builds and ships both,
and each service moves into the Go project, one PR at a time, until the
legacy workload's line can be deleted.

The legacy app must be in a directory of the project. Not its root: the Go
project's image builds from `./Dockerfile`, so `--beside` refuses a root that
has a Dockerfile of its own. Not outside it (`--beside ..`): an image builds
from a context inside the project. A legacy app at the repo root moves into a
directory first (`git mv`, and fix any paths its Dockerfile names).
