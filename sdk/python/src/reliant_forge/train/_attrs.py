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
# Where a checkpoint a framework wrote lives, as a URI (file:///..., s3://...):
# set on a recorded save when the framework says (train.ray).
ML_CHECKPOINT_URI = "ml.checkpoint.uri"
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
# The step loop's heartbeat: per rank, the Unix time in seconds of the rank's
# last beat (a step or phase boundary, a checkpoint stage, run.heartbeat()),
# observed at every export. OpenTelemetry has no heartbeat convention; it is
# a step-loop signal, so it takes a step-family name.
METRIC_HEARTBEAT = ("ml.train.heartbeat", "s")

#: Step-time histogram bounds, in seconds: 1 ms to 40 min, about 2.5x apart,
#: so a step's median falls inside a bucket (OTel's default bounds start at
#: 5 s). Advisory: a View the app configures wins.
STEP_BUCKETS = (
    0.001, 0.0025, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1.0, 2.5, 5.0,
    10.0, 25.0, 50.0, 100.0, 250.0, 500.0, 1000.0, 2500.0,
)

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

#: The phases ``ml.train.rank.step.duration`` also records per rank (forge
#: docs/proposals/ml-spec/parts/01c-training-traces-profiling.md §6): where
#: ranks of one synchronous step differ. A rank's own time is its whole step
#: less its exposed communication: the rank every other rank waits for has
#: the longest.
RANK_PHASES = frozenset({"data_wait", "comm_exposed"})

#: The closed set of ``ml.checkpoint.op`` values.
CHECKPOINT_OPS = frozenset({"save", "load", "publish"})
