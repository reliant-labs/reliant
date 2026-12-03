"""Hugging Face Trainer callback (``pip install 'reliant-forge[hf]'``)::

    from reliant_forge.train.hf import ReliantCallback
    trainer = Trainer(..., callbacks=[ReliantCallback()])

- ``on_log`` → ``run.log`` (loss, grad_norm, learning_rate and every other
  numeric value the Trainer logs), keyed by ``state.global_step``;
- ``on_step_begin`` / ``on_step_end`` → the ``run.step`` timer;
- ``on_save`` → an ``ml.checkpoint.save`` span recording the checkpoint the
  Trainer wrote (step, bytes). The Trainer writes its own checkpoint files, so
  they are recorded, not fenced: ``ml.checkpoint.published`` is true and
  ``ml.checkpoint.fenced`` false. For fenced saves, call
  ``run.checkpoints.save`` yourself instead.
"""

from __future__ import annotations

import os
from pathlib import Path
from typing import Any, Optional

from transformers import TrainerCallback

from . import _attrs as A
from ._run import Run, init


def _dir_bytes(path: Path) -> int:
    total = 0
    for root, _, files in os.walk(path):
        for f in files:
            try:
                total += os.path.getsize(os.path.join(root, f))
            except OSError:
                pass
    return total


class ReliantCallback(TrainerCallback):
    """Reports a ``transformers.Trainer`` run through ``reliant_forge.train``.
    Pass a ``Run`` or let the callback call ``train.init()`` at train begin."""

    def __init__(self, run: Optional[Run] = None, **init_kwargs: Any) -> None:
        self.run = run
        self._init_kwargs = init_kwargs
        self._step_cm = None

    def _ensure(self) -> Run:
        if self.run is None:
            self.run = init(**self._init_kwargs)
        return self.run

    def on_train_begin(self, args, state, control, **kwargs):
        run = self._ensure()
        if getattr(state, "max_steps", 0):
            run.set_total_steps(state.max_steps)

    def on_step_begin(self, args, state, control, **kwargs):
        run = self._ensure()
        self._step_cm = run.step(state.global_step + 1)
        self._step_cm.__enter__()

    def on_step_end(self, args, state, control, **kwargs):
        if self._step_cm is not None:
            cm, self._step_cm = self._step_cm, None
            cm.__exit__(None, None, None)

    def on_log(self, args, state, control, logs=None, **kwargs):
        if not logs:
            return
        scalars = {k: v for k, v in logs.items() if isinstance(v, (int, float)) and not isinstance(v, bool)}
        if scalars:
            self._ensure().log(state.global_step, scalars)

    def on_save(self, args, state, control, **kwargs):
        run = self._ensure()
        step = state.global_step
        ckpt = Path(args.output_dir) / f"checkpoint-{step}"
        size = _dir_bytes(ckpt) if ckpt.exists() else 0
        attrs = run._span_attrs(
            {
                A.ML_CHECKPOINT_STEP: step,
                A.ML_CHECKPOINT_BYTES: size,
                A.ML_CHECKPOINT_PUBLISHED: True,
                A.ML_CHECKPOINT_FENCED: False,
            }
        )
        with run._tracer.start_as_current_span(A.SPAN_CHECKPOINT_SAVE, attributes=attrs):
            pass
        run._instruments.ckpt_bytes.add(size, run._point_attrs({A.ML_CHECKPOINT_OP: "save"}))
        run._instruments.ckpt_step.set(step, run._point_attrs())

    def on_train_end(self, args, state, control, **kwargs):
        if self.run is not None:
            self.run.flush()
