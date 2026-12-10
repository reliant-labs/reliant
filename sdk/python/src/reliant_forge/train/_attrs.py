"""The ``ml.*`` names forge keeps for training (forge
docs/proposals/ml-spec/01-metrics-inventory.md, "``ml.*`` names forge keeps").
Only run, attempt, step and checkpoint get ``ml.*`` names; everything else is a
standard OpenTelemetry name or a user-named step scalar."""

from __future__ import annotations

# Resource attributes, on every signal.
ML_RUN_ID = "ml.run.id"
ML_ATTEMPT = "ml.attempt"
ML_WORLD_SIZE = "ml.world_size"

# Point / span / log attributes.
ML_RANK = "ml.rank"
ML_STEP_PHASE = "ml.step.phase"
ML_TRAIN_STEP = "ml.train.step"
ML_CHECKPOINT_OP = "ml.checkpoint.op"
ML_CHECKPOINT_STEP = "ml.checkpoint.step"
ML_CHECKPOINT_ATTEMPT = "ml.checkpoint.attempt"
ML_CHECKPOINT_BYTES = "ml.checkpoint.bytes"
ML_CHECKPOINT_PUBLISHED = "ml.checkpoint.published"
ML_CHECKPOINT_FENCED = "ml.checkpoint.fenced"
ML_CHECKPOINT_MANIFEST_DIGEST = "ml.checkpoint.manifest_digest"
# What fenced a save's publish: "ledger", "file" or "none" (no decision).
ML_CHECKPOINT_FENCE = "ml.checkpoint.fence"
# The ledger epoch of the incarnation that saved, when the ledger gave one.
ML_ATTEMPT_EPOCH = "ml.attempt.epoch"
ML_ATTEMPT_INIT_BACKEND = "ml.attempt.init.backend"

# Instruments: (name, unit).
METRIC_STEP = ("ml.train.step", "{step}")
METRIC_STEPS_TOTAL = ("ml.train.steps.total", "{step}")
METRIC_STEP_DURATION = ("ml.train.step.duration", "s")
METRIC_RANK_STEP_DURATION = ("ml.train.rank.step.duration", "s")
METRIC_TOKENS = ("ml.train.tokens", "{token}")
METRIC_SAMPLES = ("ml.train.samples", "{sample}")
METRIC_CHECKPOINT_DURATION = ("ml.checkpoint.duration", "s")
METRIC_CHECKPOINT_BYTES = ("ml.checkpoint.bytes", "By")
METRIC_CHECKPOINT_STEP = ("ml.checkpoint.step", "{step}")

# Spans.
SPAN_ATTEMPT_INIT = "ml.attempt.init"
SPAN_CHECKPOINT_SAVE = "ml.checkpoint.save"
SPAN_CHECKPOINT_LOAD = "ml.checkpoint.load"
SPAN_TRAIN_STEP = "ml.train.step"

# Log record event names.
EVENT_TRAIN_STEP = "ml.train.step"
EVENT_RUN_PARAMS = "ml.run.params"

#: The closed set of ``ml.step.phase`` values.
PHASES = frozenset({"data_wait", "forward", "backward", "optimizer", "comm_exposed", "checkpoint", "eval", "other"})

#: The closed set of ``ml.checkpoint.op`` values.
CHECKPOINT_OPS = frozenset({"save", "load", "publish"})
