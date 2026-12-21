"""PyTorch Lightning callback (``pip install 'reliant-forge[lightning]'``)::

    from reliant_forge.train.lightning import ReliantCallback
    trainer = L.Trainer(..., callbacks=[ReliantCallback()])

- ``setup`` → ``train.init()`` on each rank, once Lightning has set up the
  process group, so the run, attempt and rank resolve inside the launched
  process; it also wraps the strategy's ``CheckpointIO`` (below);
- ``on_fit_start`` → ``ml.train.steps.total`` (``max_steps``, else Lightning's
  estimate) and, when the callback started the run, ``ml.run.params`` with the
  module's ``hparams`` and the Trainer's step settings;
- one ``run.step`` per optimizer step: it opens at the first batch after the
  previous optimizer step and closes once ``trainer.global_step`` moves, so
  gradient-accumulation micro-batches belong to their step. Steps are numbered
  by ``trainer.global_step`` once taken (1, 2, …), the number a Lightning
  checkpoint saved after that step carries;
- every ``log_every_n_steps``-th step → ``run.log``: the returned ``loss``,
  each optimizer's learning rate (``lr-<Optimizer>``, ``/pg<n>`` per param
  group, as ``LearningRateMonitor`` names them), ``epoch``, and every scalar
  in ``trainer.callback_metrics`` logged since the last record; validation
  results are recorded when validation ends, epoch-level ones at train end;
- ``ml.train.samples`` from each batch's size;
- checkpoints: every save and load through the strategy's ``CheckpointIO``
  (``ModelCheckpoint``, ``trainer.save_checkpoint``, ``fit(ckpt_path=)``) gets
  an ``ml.checkpoint.save`` / ``ml.checkpoint.load`` span over the actual write
  or read, with the step, the bytes and ``ml.checkpoint.duration``. They are
  Lightning's own files, so they are recorded, not fenced
  (``ml.checkpoint.fenced = false``): under DDP Lightning writes them from rank
  0 alone, while a fenced checkpoint needs every rank's shard. For fenced saves
  call ``run.checkpoints.save`` from every rank yourself;
- the heartbeat (``ml.train.heartbeat``) beats at every step, backward,
  optimizer step and validation batch, and the time between one training batch
  ending and the next starting (the dataloader's fetch) is the step's
  ``data_wait`` phase, per rank too (``ml.train.rank.step.duration``);
- ``ReliantCallback(ddp_comm=True)`` times a DDP model's exposed gradient
  communication as ``comm_exposed`` (``train.torch.time_ddp_comm``), which the
  control plane's straggler rule subtracts from each rank's step time. Opt in:
  it replaces DDP's built-in all-reduce with a timed Python comm hook;
- ``on_exception`` → the open step's span records the exception, an ERROR log
  record carries ``exception.type`` / ``.message`` / ``.stacktrace`` with the
  step, and telemetry is flushed before the process exits.

Pass ``ReliantCallback(run)`` to use a run you started, or keyword arguments
for ``train.init`` (``ReliantCallback(log_rank=None)``). Under
``strategy="ddp_spawn"`` pass no run: the callback is pickled into each
process and starts the run there.

The callback works with ``lightning.pytorch.Trainer`` and the standalone
``pytorch_lightning.Trainer``, including when both distributions are
installed: it subclasses the ``Callback`` of each one present.
"""

from __future__ import annotations

import importlib
import logging
import math
import time
import warnings
from typing import Any, Dict, List, Mapping, Optional, Tuple



def _bases() -> Tuple[Tuple[type, ...], Tuple[type, ...], Any]:
    """The ``Callback`` and ``CheckpointIO`` classes of every installed
    Lightning distribution (``lightning.pytorch``, the standalone
    ``pytorch_lightning``), and an ``extract_batch_size``. Each Trainer checks
    ``isinstance`` against its own distribution's classes, so subclassing all
    of them makes one callback work with either Trainer when both are
    installed."""
    callbacks: List[type] = []
    ios: List[type] = []
    extract = None
    for pl, fabric in (("lightning.pytorch", "lightning.fabric"), ("pytorch_lightning", "lightning_fabric")):
        try:
            cb = importlib.import_module(pl).Callback
            io = importlib.import_module(fabric + ".plugins").CheckpointIO
            ex = importlib.import_module(pl + ".utilities.data").extract_batch_size
        except ImportError:
            continue
        callbacks.append(cb)
        ios.append(io)
        extract = extract or ex
    if not callbacks:
        raise ImportError(
            "reliant_forge.train.lightning needs PyTorch Lightning: pip install 'reliant-forge[lightning]'"
        )
    return tuple(callbacks), tuple(ios), extract


_CALLBACK_BASES, _CHECKPOINT_IO_BASES, _extract_batch_size = _bases()

from . import _attrs as A
from ._recorded import checkpoint_span, record_exception
from ._run import Run, init

__all__ = ["ReliantCallback"]

_log = logging.getLogger("reliant_forge.train")


def _scalar(v: Any) -> Optional[float]:
    """A float from a Python number or a one-element tensor, else None."""
    if isinstance(v, bool):
        return None
    if isinstance(v, (int, float)):
        return float(v)
    numel = getattr(v, "numel", None)
    if numel is not None:
        try:
            return float(v.detach().item()) if numel() == 1 else None
        except (TypeError, ValueError, RuntimeError):
            return None
    return None


def _learning_rates(optimizers: Any) -> Dict[str, float]:
    """``lr-<Optimizer>`` per optimizer, ``/pg<n>`` per param group when it
    has several, ``-<i>`` for a repeated optimizer class: the names
    Lightning's ``LearningRateMonitor`` logs."""
    out: Dict[str, float] = {}
    seen: Dict[str, int] = {}
    for opt in optimizers or []:
        base = f"lr-{type(opt).__name__}"
        n = seen.get(base, 0)
        seen[base] = n + 1
        if n:
            base = f"{base}-{n}"
        groups = getattr(opt, "param_groups", [])
        for j, group in enumerate(groups):
            lr = _scalar(group.get("lr"))
            if lr is not None:
                out[base if len(groups) == 1 else f"{base}/pg{j + 1}"] = lr
    return out


class _RecordingCheckpointIO(*_CHECKPOINT_IO_BASES):  # type: ignore[misc]
    """Delegates to the strategy's ``CheckpointIO``, recording each save and
    load as an ``ml.checkpoint.*`` span."""

    def __init__(self, inner: Any, run: Run) -> None:
        super().__init__()
        self.inner = inner
        self.run = run

    def save_checkpoint(self, checkpoint: Dict[str, Any], path: Any, storage_options: Optional[Any] = None) -> None:
        step = checkpoint.get("global_step") if isinstance(checkpoint, Mapping) else None
        with checkpoint_span(self.run, "save", path, step=step):
            self.inner.save_checkpoint(checkpoint, path, storage_options=storage_options)

    def load_checkpoint(self, path: Any, *args: Any, **kwargs: Any) -> Dict[str, Any]:
        with checkpoint_span(self.run, "load", path) as span:
            ckpt = self.inner.load_checkpoint(path, *args, **kwargs)
            step = ckpt.get("global_step") if isinstance(ckpt, Mapping) else None
            if step is not None:
                span.set_attribute(A.ML_CHECKPOINT_STEP, int(step))
        return ckpt

    def remove_checkpoint(self, path: Any) -> None:
        self.inner.remove_checkpoint(path)

    def teardown(self) -> None:
        self.inner.teardown()

    def __getattr__(self, name: str) -> Any:
        if name == "inner":  # not set yet (unpickling)
            raise AttributeError(name)
        return getattr(self.inner, name)


class ReliantCallback(*_CALLBACK_BASES):  # type: ignore[misc]
    """Reports a Lightning ``Trainer`` run through ``reliant_forge.train``.
    Pass a ``Run`` or let the callback call ``train.init(**init_kwargs)`` in
    ``setup``, on each rank."""

    def __init__(self, run: Optional[Run] = None, *, ddp_comm: bool = False, **init_kwargs: Any) -> None:
        super().__init__()
        self.run = run
        self.ddp_comm = ddp_comm
        self._init_kwargs = init_kwargs
        #: perf_counter when the last training batch ended (None: no batch
        #: to measure the next one's data wait from).
        self._batch_end_at: Optional[float] = None
        self._comm_timer: Any = None
        self._owns_run = run is None
        self._step_cm: Any = None
        self._step_from = 0
        self._step_num = 0
        #: callback_metrics values already recorded, by name (identity).
        self._seen: Dict[str, Any] = {}

    def __getstate__(self) -> Dict[str, Any]:
        # ddp_spawn pickles the Trainer: a run started here is per process.
        state = dict(self.__dict__)
        state["_step_cm"] = None
        state["_seen"] = {}
        state["_batch_end_at"] = None
        state["_comm_timer"] = None
        if self._owns_run:
            state["run"] = None
        return state

    def _ensure(self) -> Run:
        if self.run is None:
            self.run = init(**self._init_kwargs)
        return self.run

    # -- setup and teardown ----------------------------------------------------

    def setup(self, trainer: Any, pl_module: Any, stage: str) -> None:
        run = self._ensure()
        strategy = trainer.strategy
        io = strategy.checkpoint_io
        if not isinstance(io, _RecordingCheckpointIO):
            strategy.checkpoint_io = _RecordingCheckpointIO(io, run)

    def teardown(self, trainer: Any, pl_module: Any, stage: str) -> None:
        io = trainer.strategy.checkpoint_io
        if isinstance(io, _RecordingCheckpointIO):
            trainer.strategy.checkpoint_io = io.inner
        if self.run is not None:
            self.run.flush()

    def on_fit_start(self, trainer: Any, pl_module: Any) -> None:
        run = self._ensure()
        total: Any = trainer.max_steps if (trainer.max_steps or -1) > 0 else None
        if total is None:
            try:
                total = trainer.estimated_stepping_batches
            except Exception:  # an iterable dataset without a length
                total = None
        if isinstance(total, (int, float)) and math.isfinite(total) and total > 0:
            run.set_total_steps(int(total))
        if self._owns_run:
            params: Dict[str, Any] = dict(getattr(pl_module, "hparams", None) or {})
            params.update(
                {
                    "max_steps": trainer.max_steps,
                    "max_epochs": trainer.max_epochs,
                    "accumulate_grad_batches": trainer.accumulate_grad_batches,
                    "precision": str(trainer.precision),
                    "strategy": type(trainer.strategy).__name__,
                }
            )
            run.params({k: v for k, v in params.items() if v is not None})

    def on_train_start(self, trainer: Any, pl_module: Any) -> None:
        if not self.ddp_comm or self._comm_timer is not None:
            return
        from torch.nn.parallel import DistributedDataParallel

        model = getattr(trainer.strategy, "model", None)
        if not isinstance(model, DistributedDataParallel):
            _log.warning("reliant_forge.train: ddp_comm=True, but the strategy's model is not DDP: comm_exposed is not timed")
            return
        from .torch import time_ddp_comm

        try:
            self._comm_timer = time_ddp_comm(self._ensure(), model)
        except RuntimeError as e:  # DDP takes one comm hook
            _log.warning("reliant_forge.train: ddp_comm=True, but %s: comm_exposed is not timed", e)

    # -- steps -------------------------------------------------------------------

    def on_train_epoch_start(self, trainer: Any, pl_module: Any) -> None:
        # The first batch's fetch (creating the dataloader's iterator) counts.
        self._batch_end_at = time.perf_counter()
        self._ensure().heartbeat()

    def on_train_batch_start(self, trainer: Any, pl_module: Any, batch: Any, batch_idx: int) -> None:
        run = self._ensure()
        if self._batch_end_at is not None:
            run.record_phase("data_wait", time.perf_counter() - self._batch_end_at)
            self._batch_end_at = None
        if self._step_cm is None:
            self._step_from = trainer.global_step
            self._step_num = trainer.global_step + 1
            cm = self._ensure().step(self._step_num)
            cm.__enter__()
            self._step_cm = cm

    def on_train_batch_end(self, trainer: Any, pl_module: Any, outputs: Any, batch: Any, batch_idx: int) -> None:
        run = self._ensure()
        with warnings.catch_warnings():
            warnings.simplefilter("ignore")
            try:
                run.add_samples(_extract_batch_size(batch))
            except Exception:  # no tensor to size the batch by
                pass
        if self._step_cm is None or trainer.global_step == self._step_from:
            self._batch_end_at = time.perf_counter()
            return  # accumulating gradients: the optimizer step is still to come
        self._end_step(None)
        step = trainer.global_step
        every = getattr(trainer, "log_every_n_steps", 50) or 0
        if run.is_log_rank and every > 0 and step % every == 0:
            body = self._new_metrics(trainer)
            loss = outputs.get("loss") if isinstance(outputs, Mapping) else outputs
            loss_f = _scalar(loss)
            if loss_f is not None:
                body.setdefault("loss", loss_f)
            body.update(_learning_rates(trainer.optimizers))
            body["epoch"] = float(trainer.current_epoch)
            run.log(step, body)
        self._batch_end_at = time.perf_counter()

    # Heartbeats inside a step, and through validation.

    def on_before_backward(self, trainer: Any, pl_module: Any, loss: Any) -> None:
        self._ensure().heartbeat()

    def on_after_backward(self, trainer: Any, pl_module: Any) -> None:
        self._ensure().heartbeat()

    def on_before_optimizer_step(self, trainer: Any, pl_module: Any, optimizer: Any) -> None:
        self._ensure().heartbeat()

    def on_validation_batch_start(self, trainer: Any, pl_module: Any, *args: Any, **kwargs: Any) -> None:
        self._ensure().heartbeat()

    def on_validation_batch_end(self, trainer: Any, pl_module: Any, *args: Any, **kwargs: Any) -> None:
        self._ensure().heartbeat()

    def on_validation_start(self, trainer: Any, pl_module: Any) -> None:
        # Validation between training batches is not the next batch's data wait.
        self._batch_end_at = None

    def _end_step(self, exc: Optional[BaseException]) -> None:
        cm, self._step_cm = self._step_cm, None
        if cm is None:
            return
        if exc is None:
            cm.__exit__(None, None, None)
        else:
            cm.__exit__(type(exc), exc, exc.__traceback__)

    # -- metrics -----------------------------------------------------------------

    def _new_metrics(self, trainer: Any) -> Dict[str, float]:
        """Every scalar in ``trainer.callback_metrics`` logged since the last
        record: Lightning keeps the last value of each, so a value already
        recorded is the same object."""
        out: Dict[str, float] = {}
        for k, v in dict(trainer.callback_metrics).items():
            if self._seen.get(k) is v:
                continue
            f = _scalar(v)
            if f is not None:
                out[str(k)] = f
                self._seen[k] = v
        return out

    def _record_new_metrics(self, trainer: Any) -> None:
        run = self._ensure()
        if run.is_log_rank:
            body = self._new_metrics(trainer)
            if body:
                run.log(trainer.global_step, body)

    def on_sanity_check_end(self, trainer: Any, pl_module: Any) -> None:
        # The sanity check's validation results are not the run's.
        self._seen.update(dict(trainer.callback_metrics))

    def on_validation_end(self, trainer: Any, pl_module: Any) -> None:
        if not trainer.sanity_checking:
            self._record_new_metrics(trainer)
        if getattr(trainer, "training", False):
            self._batch_end_at = time.perf_counter()

    def on_train_end(self, trainer: Any, pl_module: Any) -> None:
        self._end_step(None)
        self._record_new_metrics(trainer)
        self._ensure().flush()

    # -- failure -----------------------------------------------------------------

    def on_exception(self, trainer: Any, pl_module: Any, exception: BaseException) -> None:
        # Never mask the exception Lightning is about to re-raise.
        try:
            run = self._ensure()
            step = self._step_num if self._step_cm is not None else trainer.global_step
            self._end_step(exception)
            record_exception(run, exception, step)
            run.flush()
        except Exception:  # pragma: no cover - telemetry must not fail the fit twice
            _log.warning("reliant_forge.train: could not record the exception that ended the fit", exc_info=True)
