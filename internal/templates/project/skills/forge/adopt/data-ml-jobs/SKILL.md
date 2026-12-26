---
name: adopt/data-ml-jobs
description: Adopt forge for batch, scheduled, pipeline, simulation and ML work — failed runs as issues and, once forge deploys the env, missed runs as heartbeats for schedules forge does not run (Airflow, Dagster, Prefect, dbt, pg_cron, CI schedules), version-only records of DAG and model-code deploys with an SBOM, job and cron workloads forge runs (hosted cron bounds, a cluster you run) and how obs check judges an env of crons and jobs by its runs, GPU training and the ML stack on your own cluster (early access), and eval suites as a promotion gate (forge evals, forge ml eval). Rung by rung.
emit: both
applies: any
---

# Adopt: data, batch and ML jobs

Jobs have no requests, so most of what forge judges a service by does not
apply: there are no server spans to compare. What does apply is **runs**:
did each one succeed, did it fail, did it run at all. This playbook follows
`adopt/any-stack`'s ladder for that shape.

Survey: what schedules the work (an orchestrator, cron on a VM, pg_cron, a
CI schedule, Kubernetes CronJobs), where the code is packaged (an image, a
wheel, a DAG folder), how long a run takes, whether it needs GPUs, and what
"a bad release" means here (a failed run, wrong output, a worse model).

## Rung 0: failed runs become issues

Instrument each job with its runtime's OpenTelemetry guide
(`observability/instrument/python` for most of this work), and make every
failure one log record at **ERROR** with `exception.type`,
`exception.message` and `exception.stacktrace`: issues are built from those
records, grouped by function and exception. A task framework that swallows
the exception into its own state (a failed Airflow task, a dbt error) must
log it as well. Set `service.name` per job or DAG and `service.version` to
the code version.

```bash
forge obs init prod                     # the OTEL_* variables for the workers
forge obs issues prod --service nightly-etl
```

**Missed runs:** a job that never starts logs nothing, so no issue fires, and
on rungs 0 and 1 forge cannot tell you: watch for it in the scheduler. Once
`forge env deploy` deploys the env (rung 2), give each schedule forge does not
run a `forge.Heartbeat` and have the job check in when it finishes (`forge obs
checkin`, or the raw OTLP record from SQL or curl): `HeartbeatMissed` fires
when a run is late or failed (`observability/heartbeats`). Or move the
schedule to a workload forge runs (rung 3).

## Rung 1: record what deployed

The code a scheduler runs is deployed too. After the step that ships it:

```bash
# a job image the pipeline pushed
forge release record --env prod --version "$V" --workload nightly-etl --image "ghcr.io/acme/etl@$DIGEST"
# a DAG folder, a dbt project, a wheel: no image, so version-only, with an SBOM of its lockfiles
forge release record --env prod --version "$V" --sbom-source .
```

Each workload is declared in `deploy/envs/prod.yaml` with `runtime: {type:
external}` (`deploy/record`). `forge obs changes prod` then shows when each
version went out, so a failure that starts after it lines up against it.

## Rung 2: drive the image, gate the release

A job image the team's scheduler runs (Argo Workflows, a
`KubernetesPodOperator`, an ECS task) can be built by forge and handed to the
scheduler by a `forge.OnExternal` `deploy` hook that updates the image it
runs (`deploy/external`, "Any other tool"). A DAG folder or a wheel is not an
image: build it as a `forge.ShellBuild` output (a tarball or the wheel, with
`version_cmd`) and bind a `forge.OnExternal` `deploy` hook that publishes
`$FORGE_ARTIFACT_FILE`; `forge env deploy` cuts the release and ships that
file, in an env with no image too. Gate in CI on `forge vuln scan .` (exit 1
blocks) and on your own data tests.

## Rung 3: forge runs the jobs

A job or a schedule is a workload kind; `adopt/deploy` writes the project
from the job's Dockerfile.

```python
backfill = fw.Workload {
    name = "backfill"
    kind = "job"                       # a job needs a command or args
    image = "etl"
    build = forge.DockerBuild {dockerfile = "Dockerfile", context = "."}
    command = ["python", "-m", "etl.backfill"]
}

nightly = fw.Workload {
    name = "nightly-etl"
    kind = "cron"
    image = "etl"
    build = forge.DockerBuild {dockerfile = "Dockerfile", context = "."}
    command = ["python", "-m", "etl.nightly"]
    schedule = "0 3 * * *"
}
```

| Where | Holds it to |
|---|---|
| Reliant Cloud (`forge.OnHosted`) | at least 125m CPU / 512 MiB per run, no overlapping runs, at most one run a minute, 1 h per run by default and 24 h at most, a control plane that switched hosted cron on; no GPUs (`deploy/hosting/cron`) |
| a cluster you run (`forge.OnCluster`) | exactly what you declare, Kubernetes' defaults for the rest |
| a forge Go project | also a cron worker: `forge scaffold worker <name> --kind cron --schedule "<cron>"`, a scheduler inside the server process (`workers`) |

`before = [fw.BEFORE_ALL]` gates every rollout on a job (a schema
migration): the rest waits for it to succeed.

**How `obs check` judges it.** An env that declares no service, worker,
operator or frontend is judged by the runs of its crons and jobs that
started in the after window: a failed run fails the release (exit 1,
`job_run_failed`), a succeeded run with none failed passes it (exit 0), and
no finished run is INCONCLUSIVE (`no_runs`, exit 2), final for that window.
Pick a `--window` (up to 6h) that holds a scheduled run. The runs come from
the control plane: `forge obs workloads prod --jobs all` lists them, and an
env whose runs it does not list has none to judge (a local env has none).
An env that also runs a service is judged on the service's requests.

## ML: training, serving, evals

Reliant Cloud provisions no GPUs; GPU work runs on a cluster you operate.

| You want | Load |
|---|---|
| to read a GPU cluster read-only and get a proposed `ml.k` (`forge ml discover`, no control plane needed) | `ml/discover` |
| to declare the cluster's ML stack: adopt what runs, install only what is missing (early access, by request) | `deploy/ml-stack` |
| distributed training as a Kubeflow Trainer `TrainJob`, optionally queued by Kueue (early access) | `deploy/training` |
| a model or an LLM app's release judged on an eval set before promotion | `ml/eval`, `observability/ai/evals` |

Eval suites work without a cluster: a `forge.EvalSuite` whose harness is
`exec` (a command) runs in CI with `forge evals run <env> --suite <s>`,
`forge evals check` compares the candidate's results with a baseline (exit
0 pass, 1 regressed, 2 not proven), and naming `eval:<suite>` in the env's
`delivery_policy.required_gates` makes a regression refuse the promotion.
A harness `image` runs as a Job in the env's cluster instead.

Simulations and other long CPU batches are ordinary jobs: on hosted, under
the 24-hour limit per run; longer, on a cluster you run.

## Where you stand

**What you have now:** failed runs as issues; each code deploy marked;
SBOMs of what jobs run; for jobs forge runs, a verdict per release from its
runs; for models, an eval gate.

**What the next rung adds:** from rung 0–1, moving a schedule into a `cron`
workload (rung 3) gives runs forge can see, so a release that breaks the
nightly job fails its check instead of failing silently at 3 a.m.

**What staying here costs:** schedules forge does not run are judged only
by the errors they log, and a run that never started is invisible to forge.
