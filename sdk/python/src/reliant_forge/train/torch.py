"""PyTorch helpers (``pip install 'reliant-forge[torch]'``): bundle a model and
optimizer into one checkpoint state and restore it, unwrapping DDP/FSDP-style
``.module`` wrappers. A plain training loop needs nothing else::

    run = train.init()
    run.init_process_group(backend="gloo")
    start = train.torch.resume(run, model, optimizer)   # 0 when nothing is published
    for step in run.steps(start, total):
        ...
        if step % every == 0:
            run.checkpoints.save(step, train.torch.state(model, optimizer, step=step))

``time_ddp_comm(run, ddp_model)`` records a DDP model's exposed gradient
communication per step, for the control plane's straggler rule.
"""

from __future__ import annotations

import threading
import time
from typing import Any, Dict, Optional

from ._run import Run


def _unwrap(model: Any) -> Any:
    return getattr(model, "module", model)


def state(model: Any, optimizer: Any = None, **extra: Any) -> Dict[str, Any]:
    """A checkpoint state: the model's (unwrapped) state dict, the
    optimizer's, and any ``extra`` entries."""
    out: Dict[str, Any] = {"model": _unwrap(model).state_dict()}
    if optimizer is not None:
        out["optimizer"] = optimizer.state_dict()
    out.update(extra)
    return out


def restore(st: Dict[str, Any], model: Any, optimizer: Any = None) -> None:
    _unwrap(model).load_state_dict(st["model"])
    if optimizer is not None and "optimizer" in st:
        optimizer.load_state_dict(st["optimizer"])


class CommTimer:
    """Times a DDP model's exposed gradient communication per step (see
    ``time_ddp_comm``)."""

    def __init__(self, run: Run, process_group: Any = None) -> None:
        self.run = run
        self.process_group = process_group
        self._lock = threading.Lock()
        self._pending = 0
        self._last_ready: Optional[float] = None
        self._exposed = 0.0
        self._timed = False

    def hook(self, state, bucket):  # type: ignore[no-untyped-def]
        """A DDP comm hook: ``allreduce_hook``, timed. Unannotated: DDP
        refuses a hook whose annotations are not GradBucket and
        Future[Tensor], and this module's annotations are strings."""
        from torch.distributed.algorithms.ddp_comm_hooks import default_hooks

        now = time.perf_counter()
        with self._lock:
            self._pending += 1
            if bucket.is_last():
                # Every gradient of this backward is computed: from here the
                # rank only waits.
                self._last_ready = now
        fut = default_hooks.allreduce_hook(self.process_group, bucket)

        def done(f: Any) -> Any:
            end = time.perf_counter()
            with self._lock:
                self._pending -= 1
                if self._pending == 0 and self._last_ready is not None:
                    self._exposed += max(0.0, end - self._last_ready)
                    self._last_ready = None
                    self._timed = True
            return f.value()

        return fut.then(done)

    def _step_end(self) -> None:
        with self._lock:
            timed, exposed = self._timed, self._exposed
            self._timed, self._exposed = False, 0.0
        if timed:
            self.run.record_phase("comm_exposed", exposed)


def time_ddp_comm(run: Run, model: Any, process_group: Any = None) -> CommTimer:
    """Record ``model``'s exposed gradient communication as the
    ``comm_exposed`` phase of each step (``ml.train.step.duration`` and, per
    rank, ``ml.train.rank.step.duration``)::

        model = DDP(net)
        train.torch.time_ddp_comm(run, model)

    DDP overlaps its gradient all-reduce with backward and waits for the rest
    at the end of backward, inside ``loss.backward()``, so a loop cannot time
    that wait with ``run.phase``. This registers a DDP comm hook that runs
    PyTorch's default all-reduce (``allreduce_hook``) and records, per
    backward, the time from the last gradient bucket being ready (the rank's
    own compute done) to the last all-reduce completing: what the rank waited
    on its peers. That is what the control plane subtracts from each rank's
    step time to find the straggler every other rank waits for.

    Opt in: a Python comm hook replaces DDP's built-in C++ all-reduce, which
    costs a little per bucket, and DDP takes one hook, so this raises if the
    model already has one. ``process_group`` is the group the gradients are
    reduced over; None means the one DDP was built with
    (``model.process_group``), so a DDP over a subgroup keeps reducing over
    that subgroup.
    """
    if process_group is None:
        process_group = getattr(model, "process_group", None)
    timer = CommTimer(run, process_group)
    model.register_comm_hook(process_group, timer.hook)
    run._step_end_hooks.append(timer._step_end)
    return timer


def resume(run: Run, model: Any, optimizer: Any = None, rank: Optional[int] = None) -> int:
    """Restore the newest published checkpoint into ``model`` and
    ``optimizer`` (span ``ml.checkpoint.load``); return the step to start
    from: the checkpoint's step + 1, or 0 when nothing is published."""
    store = run.checkpoints
    ckpt = store._agreed_latest()
    if ckpt is None:
        return 0
    restore(store.load(ckpt, rank=rank), model, optimizer)
    return ckpt.step + 1
