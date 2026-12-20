"""Telemetry for work a training framework does itself, shared by the
framework callbacks (``hf``, ``lightning``): checkpoints the framework writes
and reads, and the exception that ends a fit."""

from __future__ import annotations

import os
import time
import traceback
from contextlib import contextmanager
from typing import Any, Iterator, Optional

from . import _attrs as A
from ._setup import emit_log

# OpenTelemetry's exception semantic conventions (exception.*), not ml.* names.
_EXCEPTION_TYPE = "exception.type"
_EXCEPTION_MESSAGE = "exception.message"
_EXCEPTION_STACKTRACE = "exception.stacktrace"


def path_bytes(path: Any) -> Optional[int]:
    """The size of a checkpoint file, or the total of a checkpoint directory;
    None when ``path`` is not on the local filesystem (a remote URL, or not
    written yet)."""
    try:
        p = os.fspath(path)
    except TypeError:
        return None
    if os.path.isfile(p):
        return os.path.getsize(p)
    if not os.path.isdir(p):
        return None
    total = 0
    for root, _, files in os.walk(p):
        for f in files:
            try:
                total += os.path.getsize(os.path.join(root, f))
            except OSError:
                pass
    return total


@contextmanager
def checkpoint_span(
    run: Any,
    op: str,
    path: Any,
    step: Optional[int] = None,
    timed: bool = True,
    *,
    size: Optional[int] = None,
) -> Iterator[Any]:
    """An ``ml.checkpoint.save`` or ``ml.checkpoint.load`` span around a
    checkpoint the framework writes or reads at ``path``; yields the span
    (set ``ml.checkpoint.step`` on it when the step is known only after a
    load, ``ml.checkpoint.uri`` when the framework says where the checkpoint
    went). On success: ``ml.checkpoint.bytes`` from ``size`` when given, else
    from the files at ``path``,
    ``ml.checkpoint.duration{ml.checkpoint.op}`` when ``timed``, and for a
    save ``ml.checkpoint.published = true`` and ``ml.checkpoint.fenced =
    false`` (the framework's own files: recorded, never fenced) and, on rank
    0, the ``ml.checkpoint.step`` gauge."""
    name = A.SPAN_CHECKPOINT_SAVE if op == "save" else A.SPAN_CHECKPOINT_LOAD
    extra = {} if step is None else {A.ML_CHECKPOINT_STEP: int(step)}
    run.heartbeat()
    start = time.perf_counter()
    with run._tracer.start_as_current_span(name, attributes=run._span_attrs(extra)) as span:
        yield span
        if size is None:
            size = path_bytes(path)
        if size is not None:
            span.set_attribute(A.ML_CHECKPOINT_BYTES, size)
        if op == "save":
            span.set_attribute(A.ML_CHECKPOINT_PUBLISHED, True)
            span.set_attribute(A.ML_CHECKPOINT_FENCED, False)
    run.heartbeat()
    inst = run._instruments
    pa = run._point_attrs({A.ML_CHECKPOINT_OP: op})
    if timed:
        inst.ckpt_duration.record(time.perf_counter() - start, pa)
    if size:
        inst.ckpt_bytes.add(size, pa)
    if op == "save" and step is not None and run.identity.rank == 0:
        inst.ckpt_step.set(int(step), run._point_attrs())


def record_exception(run: Any, exc: BaseException, step: Optional[int] = None) -> None:
    """One ERROR log record for the exception that ended a fit on this rank,
    with OpenTelemetry's ``exception.*`` attributes, ``ml.rank`` and the step
    it failed in. The attempt's end reason is attributed by the control plane
    from the orchestrator; this record is its evidence from inside the
    process."""
    from opentelemetry._logs import SeverityNumber

    etype = type(exc)
    qualname = etype.__qualname__ if etype.__module__ == "builtins" else f"{etype.__module__}.{etype.__qualname__}"
    attrs = {
        _EXCEPTION_TYPE: qualname,
        _EXCEPTION_MESSAGE: str(exc),
        _EXCEPTION_STACKTRACE: "".join(traceback.format_exception(etype, exc, exc.__traceback__)),
    }
    if step is not None:
        attrs[A.ML_TRAIN_STEP] = int(step)
    emit_log(run._logger, None, f"{qualname}: {exc}", run._log_attrs(attrs), severity=SeverityNumber.ERROR)
