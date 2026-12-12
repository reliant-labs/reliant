---
name: adopt/rails-django-node
description: Cheat sheet for adopting forge on a Rails, Django or Node (Express, Nest, Fastify, Next.js server) app — per framework, the migrate job command forge detects or you declare, the health endpoints to probe (Rails /up, a Django or Express view), the OpenTelemetry packages and the gotchas for forked servers and job runners, and how background processes (Sidekiq, Solid Queue, Celery workers and beat, RQ, BullMQ) and scheduled tasks become worker, job and cron workloads sharing the app's image, with a Valkey forge.KeyValueStore for the queue. Rung by rung.
emit: both
applies: any
---

# Adopt: Rails, Django, Node

The framework-specific facts for `adopt/any-stack`'s ladder. Everything else
(the survey, the estimate, the phrasing) is in `adopt`; the full rung-3
walkthrough is `adopt/deploy`. This skill is what differs per framework.

## The table

| | Rails | Django | Node |
|---|---|---|---|
| Migrate (the `migrate` job's `command`) | `["bin/rails", "db:migrate"]` | `["python", "manage.py", "migrate"]` | `["npx", "prisma", "migrate", "deploy"]`, `["npx", "knex", "migrate:latest"]`, `["npx", "sequelize-cli", "db:migrate"]`, `["npx", "drizzle-kit", "migrate"]`, or the `package.json` `migrate` script |
| Liveness probe | `/up` (Rails 7.1+: 200 once the app booted, no dependency check) | none built in: a view returning 200 | none built in: a route returning 200 |
| Readiness probe | a route that checks the database | a view that checks the database | a route that checks the database |
| OTel guide | `observability/instrument/ruby` | `observability/instrument/python` | `observability/instrument/node` |
| Job runner instrumentation | `opentelemetry-instrumentation-all` includes Sidekiq | `opentelemetry-instrumentation-celery`, initialised in the `worker_process_init` signal (prefork children do not inherit the exporter) | BullMQ: the `bullmq-otel` package, `telemetry: new BullMQOtel("<name>")` on each Queue and Worker |
| Background processes | `bundle exec sidekiq`; Solid Queue `bin/jobs` | `celery -A <proj> worker`; `celery -A <proj> beat`; `rq worker` | `node dist/worker.js` (your BullMQ entrypoint) |

`forge project new --in-place --kind app` detects every migrate command in
the first row (Rails needs `bin/rails` and `db/migrate`; Django
`manage.py`; Node the dependency or the script) and writes the job. It reads
a Procfile's **`web`** line only (as dev's command): `worker:`, `release:`
and `clock:` lines are yours to declare. A compose service with no port whose
name or command mentions worker, celery, sidekiq, rq, bullmq, queue, cron or
beat becomes a `kind = "worker"` workload from the same image. Read the
`# check:` lines it writes before the first deploy.

Probe the real paths once they exist, naming both:
`probes = tiers.Probes {readinessPath = "/readyz", livenessPath = "/up"}`.
Never make liveness check the database: an outage then restarts every
replica (`adopt/monitoring`, Probes).

## Background processes are workloads

Each process type is one more `fw.Workload` in `deploy/kcl/workloads.k`,
built from the app's image with its own `command`:

```python
sidekiq = fw.Workload {
    name = "sidekiq"
    kind = "worker"
    image = api.image
    build = api.build
    command = ["bundle", "exec", "sidekiq"]
    env = {REDIS_URL = forge.KeyValueStoreRef {name = "queue"}}
}

# A scheduler must run exactly once: one replica, old pod stopped before the new starts.
beat = fw.Workload {
    name = "beat"
    kind = "worker"
    image = api.image
    build = api.build
    command = ["celery", "-A", "proj", "beat"]
    replicas = 1
    strategy = "Recreate"
}

# A scheduled task as a CronJob: obs check judges it by its runs.
nightly = fw.Workload {
    name = "nightly"
    kind = "cron"
    image = api.image
    build = api.build
    command = ["bin/rails", "reports:nightly"]
    schedule = "0 3 * * *"
}
```

| Concern | What to do |
|---|---|
| The queue's Redis | `forge.KeyValueStore {name = "queue", …}` in the env's `key_value_stores`, durable by default; a Redis-image workload loses its jobs on restart (`deploy/key-value-store`) |
| Celery beat, `clock:`, sidekiq-cron | keep them as one-replica `Recreate` workers, or move each schedule to a `kind = "cron"` workload |
| A hosted cron | at least 125m CPU / 512 MiB, one run at a time, 1 h per run by default, and a control plane that switched hosted cron on (`deploy/hosting/cron`) |
| Heroku's `release:` phase | the `migrate` job with `before = [fw.BEFORE_ALL]`: it runs before every rollout |
| Graceful stop | Sidekiq and Celery finish in-flight jobs on SIGTERM; keep jobs idempotent, a rollout stops workers |

Workers have no requests, so `obs check` judges them only through issues;
crons and jobs are judged by their runs (`observability/check`).

## Per rung

| Rung | What it means for these apps |
|---|---|
| 0 Observe | the OTel guide above, plus the job runner's instrumentation, so a failed job logs at ERROR with `exception.*` and becomes an issue |
| 1 Record | one `forge release record --env prod --version "$V" --workload web --image <ref@digest>` per image the pipeline pushed (`deploy/record`); Heroku, Render and Fly pipelines alike |
| 2 Gate & drive | the deploy tool stays: `deploy/external` has Helm, Fly, Cloud Run, ECS and Argo recipes; one hook per process type |
| 3 Host | `forge project new --in-place --kind app`, then the workloads above (`adopt/deploy`) |
| 4 Grow beside | a new forge-native Go service next to the monolith (`adopt/strangler`) |
| 5 Native | porting a Rails or Django app is a rewrite: one endpoint group at a time, behind the same route |

Gotchas seen in practice:

- **Forked servers** (Puma clustered, Gunicorn, Unicorn) must start their
  exporters after the fork, in each worker, as Celery's prefork pool must:
  an exporter started before the fork never flushes from the children.
- **`ActiveRecord::Migration` / Django migrations that lock a table** run
  before every rollout: keep them expand-then-contract (`adopt/deploy`).
- **`DATABASE_URL` and `REDIS_URL`** are per env; `forge.DatabaseRef` and
  `forge.KeyValueStoreRef` deliver them, `forge.ManagedSecret` the rest.

## Where you stand

**What you have now:** the framework's migrate, probe, telemetry and worker
facts, mapped onto workloads and rungs.

**What the next rung adds:** from rung 0, deploy markers and SBOMs per
release (rung 1); from rung 2 or 3, workers, crons and the web process cut
into one release and promoted together by digest.

**What staying here costs:** each process type you do not declare is
deployed and judged outside forge; a Redis without durability loses queued
jobs on restart.
