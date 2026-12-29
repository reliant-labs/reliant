"""The step loop's per-rank heartbeat, ``ml.train.heartbeat``.

A rank beats from its own training loop: every step and phase boundary,
every checkpoint stage, each framework callback hook and ``run.heartbeat()``.
A beat is one ``time.time()`` stored on the run, nothing more. The value is
observed by the metric reader's export thread, not by the loop, so:

- a rank whose loop is stuck (a collective that never completes, a deadlock)
  keeps being reported with a last beat that no longer moves;
- a rank whose process is frozen or gone (SIGSTOP, a dead node) stops being
  reported at all.

The control plane tells the two apart from the beat's value and the time of
its newest report, and raises ``hang-detected`` when a rank's last beat is
older than its threshold while its pod is Running (control-plane
internal/mltraining/runfindings.go). A beat comes only from the loop, so a
phase longer than that threshold with no beat inside it (a long evaluation,
a monolithic save) looks like a hang: call ``run.heartbeat()`` inside it.

One observable gauge per meter observes every live run created on it, since
OpenTelemetry keeps the first callback when an instrument name is registered
twice on one meter.
"""

from __future__ import annotations

import threading
import weakref
from typing import Any, Dict, Iterable, List, Tuple

from opentelemetry.metrics import CallbackOptions, Observation

from . import _attrs as A

_lock = threading.Lock()
# id(meter) -> (meter, the runs it observes). The meter is held so its id is
# never reused by another meter while the entry exists.
_by_meter: Dict[int, Tuple[Any, "weakref.WeakSet[Any]"]] = {}


def register(meter: Any, run: Any) -> None:
    """Observe ``run``'s heartbeat (``run._heartbeat_observations()``) on
    ``meter``'s ``ml.train.heartbeat`` gauge, creating the gauge the first
    time the meter is seen."""
    with _lock:
        entry = _by_meter.get(id(meter))
        if entry is None or entry[0] is not meter:
            runs: "weakref.WeakSet[Any]" = weakref.WeakSet()

            def observe(options: CallbackOptions, runs: "weakref.WeakSet[Any]" = runs) -> Iterable[Observation]:
                out: List[Observation] = []
                for r in list(runs):
                    out.extend(r._heartbeat_observations())
                return out

            name, unit = A.METRIC_HEARTBEAT
            meter.create_observable_gauge(
                name,
                callbacks=[observe],
                unit=unit,
                description="Unix time of this rank's last step-loop beat (step and phase boundaries, checkpoint stages).",
            )
            entry = (meter, runs)
            _by_meter[id(meter)] = entry
        entry[1].add(run)
