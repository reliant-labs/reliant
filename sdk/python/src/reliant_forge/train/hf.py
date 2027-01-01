"""Hugging Face Trainer callback (``pip install 'reliant-forge[hf]'``)::

    from reliant_forge.train.hf import ReliantCallback
    trainer = Trainer(..., callbacks=[ReliantCallback()])

- ``on_log`` → ``run.log`` (loss, grad_norm, learning_rate and every other
  numeric value the Trainer logs), keyed by ``state.global_step``;
- ``on_step_begin`` / ``on_step_end`` → the ``run.step`` timer;
- the time from one step ending (and its logging, evaluation and saving) to
  the next beginning, the batch fetch, → the step's ``data_wait`` phase, per
  rank too (``ml.train.rank.step.duration``);
- the heartbeat (``ml.train.heartbeat``) beats at every step, micro-batch,
  optimizer step and evaluation batch;
- ``on_save`` → an ``ml.checkpoint.save`` span recording the checkpoint the
  Trainer wrote (step, bytes). The Trainer writes its own checkpoint files, so
  they are recorded, not fenced: ``ml.checkpoint.published`` is true and
  ``ml.checkpoint.fenced`` false. For fenced saves, call
  ``run.checkpoints.save`` yourself instead.
"""

from __future__ import annotations

import time
from pathlib import Path
from typing import Any, Optional

from transformers import TrainerCallback

from ._recorded import checkpoint_span
from ._run import Run, init


class ReliantCallback(TrainerCallback):
    """Reports a ``transformers.Trainer`` run through ``reliant_forge.train``.
    Pass a ``Run`` or let the callback call ``train.init()`` at train begin."""

    def __init__(self, run: Optional[Run] = None, **init_kwargs: Any) -> None:
        self.run = run
        self._init_kwargs = init_kwargs
        self._step_cm = None
        #: perf_counter when the last step's own work ended (None: no step
        #: to measure the next one's data wait from).
        self._fetch_from = None

    def _ensure(self) -> Run:
        if self.run is None:
            self.run = init(**self._init_kwargs)
        return self.run

    def on_train_begin(self, args, state, control, **kwargs):
        run = self._ensure()
        if getattr(state, "max_steps", 0):
            run.set_total_steps(state.max_steps)
        self._fetch_from = time.perf_counter()

    def on_step_begin(self, args, state, control, **kwargs):
        run = self._ensure()
        if self._fetch_from is not None:
            run.record_phase("data_wait", time.perf_counter() - self._fetch_from)
            self._fetch_from = None
        self._step_cm = run.step(state.global_step + 1)
        self._step_cm.__enter__()

    def on_step_end(self, args, state, control, **kwargs):
        if self._step_cm is not None:
            cm, self._step_cm = self._step_cm, None
            cm.__exit__(None, None, None)
        self._fetch_from = time.perf_counter()

    def _beat(self, *, refetch: bool = False) -> None:
        self._ensure().heartbeat()
        if refetch and self._fetch_from is not None:
            # Logging, evaluating and saving are not the next batch's fetch.
            self._fetch_from = time.perf_counter()

    def on_epoch_begin(self, args, state, control, **kwargs):
        self._fetch_from = time.perf_counter()
        self._beat()

    def on_substep_end(self, args, state, control, **kwargs):
        self._beat()

    def on_pre_optimizer_step(self, args, state, control, **kwargs):
        self._beat()

    def on_optimizer_step(self, args, state, control, **kwargs):
        self._beat()

    def on_prediction_step(self, args, state, control, **kwargs):
        self._beat()

    def on_evaluate(self, args, state, control, **kwargs):
        self._beat(refetch=True)

    def on_log(self, args, state, control, logs=None, **kwargs):
        if not logs:
            return
        scalars = {k: v for k, v in logs.items() if isinstance(v, (int, float)) and not isinstance(v, bool)}
        if scalars:
            self._ensure().log(state.global_step, scalars)
        self._beat(refetch=True)

    def on_save(self, args, state, control, **kwargs):
        run = self._ensure()
        step = state.global_step
        # on_save runs after the Trainer has written the checkpoint: record
        # it, without a duration.
        with checkpoint_span(run, "save", Path(args.output_dir) / f"checkpoint-{step}", step=step, timed=False):
            pass
        self._beat(refetch=True)

    def on_train_end(self, args, state, control, **kwargs):
        if self.run is not None:
            self.run.flush()
