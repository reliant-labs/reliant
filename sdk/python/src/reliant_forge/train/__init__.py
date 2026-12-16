"""reliant_forge.train: training-run telemetry and fenced checkpoints.

A thin layer over OpenTelemetry that tags every signal with the run, the
attempt and the rank, in the names forge's training views read::

    from reliant_forge import train

    run = train.init(total_steps=1000)          # identity from FORGE_RUN, RANK, ...
    run.init_process_group(backend="gloo")      # span ml.attempt.init
    start = 0
    if (ckpt := run.checkpoints.latest_published()) is not None:
        state = run.checkpoints.load(ckpt)
        start = ckpt.step + 1
    for step in run.steps(start, 1000):
        with run.phase("forward"):
            ...
        run.log(step, loss=loss, lr=lr)
        if step % 100 == 0:
            run.checkpoints.save(step, state_dict)  # fenced publish

torch, transformers, lightning and ray are optional (``reliant-forge[torch]``,
``[hf]``, ``[lightning]``, ``[ray]``) and imported only when used:
``reliant_forge.train.torch``, ``reliant_forge.train.hf.ReliantCallback``,
``reliant_forge.train.lightning.ReliantCallback`` and
``reliant_forge.train.ray`` (a Ray Train ``train_loop_per_worker``).
"""

from ._attrs import (
    CHECKPOINT_OPS,
    EVENT_RUN_PARAMS,
    EVENT_TRAIN_STEP,
    ML_ATTEMPT,
    ML_ATTEMPT_INIT_BACKEND,
    ML_CHECKPOINT_ATTEMPT,
    ML_CHECKPOINT_BYTES,
    ML_ATTEMPT_EPOCH,
    ML_CHECKPOINT_FENCE,
    ML_CHECKPOINT_FENCED,
    ML_CHECKPOINT_MANIFEST_DIGEST,
    ML_CHECKPOINT_URI,
    ML_CHECKPOINT_OP,
    ML_CHECKPOINT_PUBLISHED,
    ML_CHECKPOINT_STEP,
    ML_RANK,
    ML_RUN_ID,
    ML_STEP_PHASE,
    ML_TRAIN_STEP,
    ML_WORLD_SIZE,
    PHASES,
)
from ._checkpoint import (
    CheckpointError,
    CheckpointStore,
    IncompleteCheckpointError,
    LedgerUnavailableError,
    PublishedCheckpoint,
    SaveResult,
    StaleAttemptError,
)
from ._identity import Identity, resolve as resolve_identity
from ._run import Run, init

__all__ = [
    "init",
    "Run",
    "Identity",
    "resolve_identity",
    "CheckpointStore",
    "PublishedCheckpoint",
    "SaveResult",
    "CheckpointError",
    "StaleAttemptError",
    "IncompleteCheckpointError",
    "LedgerUnavailableError",
    "PHASES",
    "CHECKPOINT_OPS",
    "ML_RUN_ID",
    "ML_ATTEMPT",
    "ML_WORLD_SIZE",
    "ML_RANK",
    "ML_STEP_PHASE",
    "ML_TRAIN_STEP",
    "ML_CHECKPOINT_OP",
    "ML_CHECKPOINT_STEP",
    "ML_CHECKPOINT_ATTEMPT",
    "ML_CHECKPOINT_BYTES",
    "ML_CHECKPOINT_PUBLISHED",
    "ML_CHECKPOINT_FENCED",
    "ML_CHECKPOINT_MANIFEST_DIGEST",
    "ML_CHECKPOINT_URI",
    "ML_CHECKPOINT_FENCE",
    "ML_ATTEMPT_EPOCH",
    "ML_ATTEMPT_INIT_BACKEND",
    "EVENT_TRAIN_STEP",
    "EVENT_RUN_PARAMS",
]
