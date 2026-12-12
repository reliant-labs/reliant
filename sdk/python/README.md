# reliant-forge

forge's Python SDK. It holds two modules. `reliant_forge.genai`: OpenTelemetry
span helpers that give an app's model calls, agent turns, tool calls and workflow runs
the shape of the [OpenTelemetry GenAI semantic conventions](https://opentelemetry.io/docs/specs/semconv/gen-ai/),
so forge's built-in AI dashboards (tokens, cost, latency, errors by model, agent,
tool and workflow) draw them with nothing else to configure. `reliant_forge.train`:
training-run telemetry and fenced checkpoints ([Training](#training)).

It is the twin of forge's Go package `pkg/observe/genai` and of the TypeScript
subpath `@reliantlabs/forge-web-runtime/genai`: the same helpers, name for name, and
the same attributes (`gen_ai.*`, `forge.ai.*`). All three replay one set of golden
vectors (`pkg/observe/genai/testdata/sdk_vectors.json`) in their tests, so they
cannot drift.

The helpers are a thin layer over upstream OpenTelemetry, never a tracing library of
their own: every span goes to the global tracer provider. No helper records a prompt
or a completion: spans carry metadata only (models, tokens, timings, tool names,
errors).

Status: 0.x, until a design partner confirms the API. Apache-2.0. Not yet published to
PyPI (verify availability of the name `reliant-forge` on PyPI before first publish);
install from this directory (`pip install ./sdk/python`).

## Export

`forge obs init` prints the standard OpenTelemetry variables
(`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_HEADERS`,
`OTEL_EXPORTER_OTLP_PROTOCOL=http/protobuf`, `OTEL_SERVICE_NAME`,
`OTEL_RESOURCE_ATTRIBUTES`). Export them, then either:

```python
from reliant_forge import genai

genai.configure()  # needs the otlp extra: pip install 'reliant-forge[otlp]'
```

which builds a tracer provider from those variables with `KeepSampler`, or keep the
provider you already have and wrap its sampler:

```python
TracerProvider(sampler=genai.KeepSampler(ParentBased(TraceIdRatioBased(0.1))))
```

Under the `opentelemetry-instrument` agent, `OTEL_TRACES_SAMPLER=forge_genai_keep`
selects it (`OTEL_TRACES_SAMPLER_ARG` is the ratio for every other span).

`KeepSampler` keeps every AI span whatever the base sampler decides: they are few,
and every token total is a sum over them.

## Spans

```text
invoke_workflow <workflow>    start_workflow   one segment of a run
  workflow.node <node>        start_node
    invoke_agent <agent>      start_agent      one agent turn
      chat <model>            start_chat       one model call
      execute_tool <tool>     start_tool       one tool call
```

Every level is optional. Each helper is a context manager (`with` and `async with`)
and a decorator. Leaving the block ends the span with its outcome: an exception is a
failed call, a cancellation is not.

```python
from reliant_forge import genai

with genai.scoped({genai.ATTR_USER_ID: user.id}):
    with genai.start_agent(name="triager", conversation_id=chat_id):
        with genai.start_chat(provider="openai", model="gpt-5") as span:
            resp = client.chat.completions.create(model="gpt-5", messages=messages)
            genai.set_response(span, genai.Response(
                model=resp.model,
                id=resp.id,
                finish_reasons=[c.finish_reason for c in resp.choices],
                usage=genai.Usage(
                    input_tokens=resp.usage.prompt_tokens,
                    output_tokens=resp.usage.completion_tokens,
                ),
            ))

@genai.start_tool(name="grep", type="function")
def grep(pattern: str) -> list[str]:
    ...
```

For a streamed response call `genai.first_token(span)` when the first chunk arrives,
and `genai.retry_wait(span, genai.Retry(attempt=1, status_code=429, delay_ms=500))`
before each retry. `Response.cost_usd` is a cost the provider or gateway reported,
never an estimate.

## Training

`reliant_forge.train` tags a training process's telemetry with its run, attempt and
rank, in the `ml.*` names forge keeps (forge `docs/proposals/ml-spec/01-metrics-inventory.md`),
and saves sharded checkpoints that a stale attempt can never publish. It is a thin
layer over OpenTelemetry with no hard dependency beyond it; torch and transformers
are optional and imported only when used:

```sh
pip install './sdk/python[otlp]'          # core + OTLP/HTTP export
pip install './sdk/python[otlp,torch]'    # + reliant_forge.train.torch helpers
pip install './sdk/python[otlp,hf]'       # + the Hugging Face Trainer callback
pip install './sdk/python[otlp,lightning]' # + the PyTorch Lightning callback
```

```python
from reliant_forge import train
from reliant_forge.train import torch as rt

run = train.init(total_steps=1000, mesh={"dp": 4}, params={"lr": 3e-4})
run.init_process_group(backend="gloo")          # span ml.attempt.init
start = rt.resume(run, model, opt)              # newest published checkpoint, else 0
for step in run.steps(start, 1000):             # ml.train.step, ml.train.step.duration, ...
    with run.phase("forward"):
        loss = model(x)
    with run.phase("backward"):
        loss.backward()
    with run.phase("optimizer"):
        opt.step()
    run.add_tokens(n_tokens)
    run.log(step, {"train/loss": loss.item(), "lr": lr})   # step-keyed log record
    if step % 100 == 0:
        with run.phase("checkpoint"):
            run.checkpoints.save(step, rt.state(model, opt))
run.close()
```

### Identity

| Value                  | From (first wins)                                                                                                                                                                                                                                                                                                  |
| ---------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `ml.run.id`            | `init(run_id=)`, `FORGE_RUN` (the JobSet uid), else a generated id with a warning (an untracked run cannot be joined to its JobSet)                                                                                                                                                                                |
| `ml.attempt` (1-based) | `init(attempt=)`, `FORGE_ATTEMPT`, `FORGE_RESTART_ATTEMPT` + 1 (JobSet's 0-based restart attempt), else 1                                                                                                                                                                                                          |
| rank, world size       | `init(rank=, world_size=)`, torch.distributed when initialised, `RANK` / `WORLD_SIZE` (and `LOCAL_RANK`), else 0 of 1                                                                                                                                                                                              |
| checkpoint root        | `init(checkpoint_root=)`, `FORGE_CHECKPOINT_ROOT`; `FORGE_CHECKPOINT_DIR` overrides the attempt's own directory, `FORGE_RESUME_FROM` the checkpoint to resume                                                                                                                                                      |
| a rewind               | `FORGE_RESUME_FROM` with `FORGE_RESUME_ATTEMPT` (ML remediation's rewind past a loss spike) applies to that attempt only, and no later attempt resumes a checkpoint the rewind discarded (an earlier attempt's past that step); `FORGE_SKIP_DATA` (`<from>:<to>`) is `run.skip_data`, the steps whose data to skip |

With `configure=True` (the default) and no global provider set, `init` builds a
tracer, meter and logger provider from the standard `OTEL_*` env (OTLP/HTTP with the
`otlp` extra; without it, a warning and nothing exported), with `ml.run.id`,
`ml.attempt` and `ml.world_size` merged into the env resource. When the app has
already set a global provider (or passes `tracer_provider=` / `meter_provider=` /
`logger_provider=`), `init` uses it and puts the three run attributes on every point,
span and log record it emits instead: the resource cannot change once built. The
trade-off: three more attributes per point, and the app's own telemetry is not tagged
with the run. `ml.rank` is always a point, span or log attribute, never a resource one.

### What it emits

| Signal         | Name                                                       | Attributes                                                                                                                |
| -------------- | ---------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------- |
| gauge `{step}` | `ml.train.step`                                            | `ml.rank`                                                                                                                 |
| gauge `{step}` | `ml.train.steps.total`                                     | —                                                                                                                         |
| histogram `s`  | `ml.train.step.duration`                                   | `ml.step.phase` (data_wait, forward, backward, optimizer, comm_exposed, checkpoint, eval, other); the whole step has none |
| histogram `s`  | `ml.train.rank.step.duration`                              | `ml.rank`                                                                                                                 |
| counters       | `ml.train.tokens` `{token}`, `ml.train.samples` `{sample}` | —                                                                                                                         |
| histogram `s`  | `ml.checkpoint.duration`                                   | `ml.checkpoint.op` (save, load, publish)                                                                                  |
| counter `By`   | `ml.checkpoint.bytes`                                      | `ml.checkpoint.op`                                                                                                        |
| gauge `{step}` | `ml.checkpoint.step`                                       | — (the last published step)                                                                                               |
| span           | `ml.train.step`                                            | the first step of the attempt, then every `step_span_every`-th (100)                                                      |
| span           | `ml.attempt.init`                                          | `ml.attempt.init.backend`                                                                                                 |
| span           | `ml.checkpoint.save`                                       | `ml.checkpoint.step`, `.bytes`, `.published`, `.fenced`, `.manifest_digest`                                               |
| span           | `ml.checkpoint.load`                                       | `ml.checkpoint.step`, `.attempt` (the writer), `.bytes`                                                                   |
| log record     | `ml.train.step`                                            | `ml.train.step`, `ml.rank`; body `{name: float}` from `run.log`, on `log_rank` (0) only                                   |
| log record     | `ml.run.params`                                            | `ml.rank`; body: params, world size, framework versions, `mesh.<dim>` sizes and `mesh.coord.<dim>` coordinates            |
| ERROR log      | (unnamed, from the Lightning callback)                     | `exception.type`, `.message`, `.stacktrace`, `ml.train.step`, `ml.rank`: the exception that ended the fit                 |

Every span carries `ml.rank`. The SDK reports no goodput number: the control plane
computes time-based goodput from these inputs. `run.goodput()` is a local,
informational share of wall time spent in steps, never exported.

### Fenced checkpoints

```
$FORGE_CHECKPOINT_ROOT/
  EPOCH                                  highest attempt that has started; only increases
  attempt-<n>/step-<k>/
    shard-<rank>.pt  shard-<rank>.done   .done = {"sha256", "bytes"}, after the shard is fsynced
    manifest.json                        written LAST by rank 0 once every .done exists
  published/step-<k>.json                {"attempt", "step", "manifest", "manifest_digest"}
```

`init` raises `EPOCH` to its attempt. `run.checkpoints.save(step, state)` writes this
rank's shard (`state` is bytes, a callable taking a binary file, or an object:
`torch.save` when torch is imported, else pickle), then rank 0 waits for every
rank's `.done` (a torch.distributed barrier, or polling for `barrier_timeout`),
writes the manifest and publishes by exclusively creating `published/step-<k>.json`,
only while `EPOCH` still equals its attempt. Otherwise the save stays an orphan, its
span gets `ml.checkpoint.fenced = true`, and `StaleAttemptError` is raised
(`init(on_stale="log")` logs instead); a checkpoint missing a shard raises
`IncompleteCheckpointError` and is never published. With a process group every rank
gets rank 0's outcome. `latest_published()` and `load()` read only `published/`, and
`load` verifies the shard's digest.

**Limitation:** the EPOCH check and the exclusive create are two operations, so the
file fence is best-effort across hosts on a shared POSIX filesystem. The durable fence
is the control plane's training-run ledger, below.

### The ledger fence

With a ledger configured, the control plane decides every publish
([forge docs/proposals/ml-training-ledger.md](../../docs/proposals/ml-training-ledger.md)).
Set the non-secret `FORGE_ML_LEDGER_URL` at pod startup and point
`FORGE_ML_LEDGER_TOKEN_FILE` at the token in an optional directory mount of an
`ml_ledger_token` `forge.ControlPlaneSecret` (see the `deploy/training` skill).
Do not source the URL from an optional Secret env var: it cannot pick up a first
delivery after startup. The SDK reads configuration once, but re-reads the token
on every call. In auto mode a missing token uses the file fence until delivery;
the next save retries the ledger without restarting. With no URL or no token-file
setting nothing changes.

| Variable                     | Meaning                                                                     |
| ---------------------------- | --------------------------------------------------------------------------- |
| `FORGE_ML_LEDGER_URL`        | the control plane's base URL                                                |
| `FORGE_ML_LEDGER_TOKEN_FILE` | a file holding an `ml:ledger` token bound to the env, re-read on every call |
| `FORGE_ML_LEDGER`            | `auto` (default), `required` or `off`; `init(ledger=...)` overrides it      |
| `FORGE_ML_LEDGER_TIMEOUT`    | seconds a call retries before the save degrades (default 30)                |
| `FORGE_INCARNATION`          | only for ranks with no torch.distributed process group: 32 hex digits       |

- **Each process-group incarnation writes its own prefix,**
  `attempt-<n>/phase-<hex>/incarnation-<hex>/step-<k>/`, so a replacement group of the
  same attempt never collides with its predecessor's files. Rank 0 draws the
  incarnation and every rank takes it before reserving a shard.
- **Rank 0 begins the attempt** when the store is built and gets an epoch. A publish
  presents it after the file EPOCH check, and the ledger refuses a stale incarnation's
  atomically: `StaleAttemptError`, as for a file-fenced save.
- **An unreachable ledger never stops training.** Past the timeout the save publishes
  through the file fence (`SaveResult.fence == "file"`), keeps a claim under
  `pending/` and reports it at the next contact; a claim from a superseded attempt
  moves to `orphaned/` and is never resumed. `FORGE_ML_LEDGER=required` refuses to
  fall back and raises `LedgerUnavailableError`.
- **Resume is bound to this run's storage** (decision 8). Each candidate, the
  checkpoint the ledger hands the attempt and every record in `published/`, newest step
  first, is used only when its manifest and every shard lie inside this checkpoint root,
  the manifest has the recorded digest, and every shard's sha256 matches the manifest;
  a candidate that fails is refused with a warning and the next newest is tried. So a
  stolen ledger token cannot make training load bytes it did not write.
  `FORGE_CHECKPOINT_DIR` must lie inside the root. With a process group, `load()` is
  collective: call it from every rank, as `save()`.
- Every save span carries `ml.checkpoint.fence` (`ledger`, `file` or `none`) and, once
  the ledger answered, `ml.attempt.epoch`. `run.close()` records how the attempt ended.

### Dump requests

forge's ML remediation executor answers a hung or straggling run with a `dump`
action by recording a request, never by entering the pod: a Kubernetes Event on
each of the run's pods (reason `ForgeRemediation`, action `dump`, annotation
`forge.dev/remediation-dump-request: <action id>`). Inside a pod, `train.init()`
starts a daemon thread that polls its own pod's Events and, for each request it
has not handled, dumps from inside the process:

- the Python stacks of every thread (`faulthandler`), always;
- PyTorch's NCCL flight recorder when torch runs NCCL: by writing PyTorch's debug
  pipe when `TORCH_NCCL_DEBUG_INFO_PIPE_FILE` is set (PyTorch then writes its dump to
  `TORCH_NCCL_DEBUG_INFO_TEMP_FILE<rank>`), else
  `torch._C._distributed_c10d._dump_nccl_trace()` beside the stacks. A CPU (gloo) run
  has no flight recorder; its stacks stand alone.

The files go to `<dump dir>/<action id>/rank-<rank>.stacks.txt` (and
`.nccl_trace.pkl`), and each dump is one `ml.attempt.dump` log record
(`ml.attempt.dump.request`, `ml.attempt.dump.files`). A request recorded before the
process started is not dumped: it was meant for an earlier container.

The watch reads the API server with the pod's ServiceAccount token, which needs one
rule in the training namespace: `events: list`. Without it the watch logs one
warning and stops; it never fails training.

| Variable                    | Meaning                                                                                             |
| --------------------------- | --------------------------------------------------------------------------------------------------- |
| `FORGE_ML_DUMP_REQUESTS`    | `auto` (default: on inside a pod) or `off`; `init(dump_requests=...)` overrides it                  |
| `FORGE_ML_DUMP_DIR`         | where dumps go (default `<FORGE_CHECKPOINT_ROOT>/dumps` for a local root, else `<tmp>/forge-dumps`) |
| `FORGE_ML_DUMP_POLL`        | seconds between polls (default 15)                                                                  |
| `POD_NAME`, `POD_NAMESPACE` | the pod (default `HOSTNAME` and the ServiceAccount's namespace)                                     |

### Hugging Face Trainer

```python
from reliant_forge.train.hf import ReliantCallback
trainer = Trainer(..., callbacks=[ReliantCallback()])   # or ReliantCallback(run)
```

`on_log` sends every numeric value the Trainer logs (loss, grad_norm, learning_rate,
…) to `run.log`; `on_step_begin` / `on_step_end` time the step; `on_save` records the
checkpoint the Trainer wrote as an `ml.checkpoint.save` span (step, bytes). The
Trainer writes its own checkpoint files, so they are recorded, not fenced; for fenced
saves call `run.checkpoints.save` yourself.

### PyTorch Lightning

```python
from reliant_forge.train.lightning import ReliantCallback
trainer = L.Trainer(..., callbacks=[ReliantCallback()])   # or ReliantCallback(run)
```

Works with `lightning.pytorch.Trainer` and the standalone `pytorch_lightning.Trainer`,
even with both installed: the callback subclasses each installed distribution's `Callback`.

| Lightning                                                 | `reliant_forge.train`                                                                                                                             |
| --------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------- |
| `setup` (the process group is up)                         | `train.init(**kwargs)` on each rank, unless you passed a run                                                                                      |
| `on_fit_start`                                            | `ml.train.steps.total` (`max_steps`, else Lightning's estimate); `ml.run.params` with the module's `hparams` and the Trainer's step settings      |
| first batch after an optimizer step … `global_step` moves | one `run.step`, numbered by `global_step` once taken (1, 2, …, the step a checkpoint saved then carries); accumulation micro-batches belong to it |
| every `log_every_n_steps`-th step                         | `run.log`: `loss`, `lr-<Optimizer>` (`/pg<n>` per param group, as `LearningRateMonitor` names them), `epoch`, new scalars in `callback_metrics`   |
| `on_validation_end`, `on_train_end`                       | `run.log` of the validation and epoch-level scalars logged since the last record                                                                  |
| each batch                                                | `ml.train.samples` by the batch's size                                                                                                            |
| the strategy's `CheckpointIO` save / load                 | `ml.checkpoint.save` / `.load` span over the write or read, with step, bytes and `ml.checkpoint.duration`; `ml.checkpoint.step` after a save      |
| `on_exception`                                            | the open step's span records the exception (status ERROR); an ERROR log record with `exception.type`, `.message`, `.stacktrace` and the step      |

Checkpoints go through Lightning's own `CheckpointIO` (`ModelCheckpoint`,
`trainer.save_checkpoint`, `fit(ckpt_path=)`): the callback wraps it for the fit and
restores it at teardown, so every save and load is timed where it happens. They are
Lightning's files, so they are recorded, not fenced (`ml.checkpoint.fenced = false`):
under DDP Lightning writes one file from rank 0, while a fenced checkpoint needs every
rank's shard under the shared root. For fenced saves, call `run.checkpoints.save`
from every rank (for example in your `LightningModule`'s `on_train_batch_end`) and
resume with `train.torch.resume`. The exception record is the attempt's evidence from
inside the process; its end reason is attributed by the control plane from the
orchestrator. Under `strategy="ddp_spawn"` pass no run: the callback is pickled into
each process and starts the run there.

### Example

`examples/train_gloo.py` is a CPU DDP (gloo) run of a small MLP using all of the
above; `examples/Dockerfile.train` packages it:

```sh
docker build -f sdk/python/examples/Dockerfile.train -t forge-train-gloo:dev sdk/python
docker run --rm -e OTEL_SDK_DISABLED=true -e TOTAL_STEPS=20 -e CKPT_EVERY=5 \
  -e STEP_SLEEP_SECONDS=0 forge-train-gloo:dev
```

Its knobs: `TOTAL_STEPS` (600), `CKPT_EVERY` (50), `STEP_SLEEP_SECONDS` (0.25, about
2.5 minutes in all), `BATCH_SIZE` (32), `FORGE_CHECKPOINT_ROOT` (`/ckpt` in the image).
The entrypoint is `torchrun`, which reads Kubeflow Trainer's `PET_*` env
(`PET_NPROC_PER_NODE=2` runs two processes).

## Develop

```sh
python3 -m venv .venv && .venv/bin/pip install -e '.[test]' && .venv/bin/pytest
# the torch tests (a two-process gloo world) and the HF and Lightning callback tests
# run when the extras are installed (CPU torch, no downloads at test time):
.venv/bin/pip install -e '.[test,hf,lightning]' --extra-index-url https://download.pytorch.org/whl/cpu
```

`scripts/ci-python-sdk-test.sh` at the repository root does the same in CI.
