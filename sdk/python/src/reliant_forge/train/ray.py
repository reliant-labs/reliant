"""Ray Train (``pip install 'reliant-forge[ray]'``): the same run, attempt,
step and checkpoint telemetry as a TrainJob, from a ``train_loop_per_worker``::

    import ray.train
    from reliant_forge.train import ray as forge_ray

    def train_loop_per_worker(config):
        run = forge_ray.init(total_steps=config["steps"])   # rank from ray.train.get_context()
        for step in run.steps(0, config["steps"]):          # ml.train.step, ml.train.step.duration, ...
            loss = train_step()
            run.log(step, loss=loss)                        # ml.train.step log record (rank 0)
            if step % 100 == 0:
                forge_ray.report({"loss": loss}, checkpoint=ray.train.Checkpoint.from_directory(d))
        run.close()

Identity (forge's ``deploy/ray`` template sets the env on every Ray node):

- ``ml.run.id``: ``init(run_id=)``, ``FORGE_RUN``, else ``ray:<namespace>/<cluster>``
  from ``FORGE_RAY_CLUSTER`` (the pod's ``ray.io/cluster`` label) and
  ``K8S_NAMESPACE`` (else ``POD_NAMESPACE``, else the pod's ServiceAccount
  namespace); with neither, a generated id with a warning, as ``train.init``;
- ``ml.attempt``: as ``train.init`` (``FORGE_ATTEMPT``, ``FORGE_RESTART_ATTEMPT``
  + 1, else 1). The control plane takes a Ray run's attempt from the RayCluster
  the rows came from, not from this attribute;
- rank and world size: ``ray.train.get_context()``'s world rank and size;
- resource attributes ``ray.cluster.name`` and ``k8s.namespace.name`` beside
  ``ml.run.id``, ``ml.attempt`` and ``ml.world_size``: the control plane joins
  the rows to the Ray run by them.

``report`` wraps ``ray.train.report``: a checkpoint reported to Ray is recorded
as an ``ml.checkpoint.save`` span over the report (Ray's upload included) with
``ml.checkpoint.step``, ``ml.checkpoint.uri`` (where Ray persisted it),
``ml.checkpoint.bytes`` (for a local checkpoint directory) and
``ml.checkpoint.duration``. Ray writes and keeps its own checkpoints, so they
are recorded, not fenced (``ml.checkpoint.fenced = false``).

**The ledger fence is not supported for Ray in v1.** ``init`` runs with
``ledger="off"``: ``run.checkpoints`` (when you set ``FORGE_CHECKPOINT_ROOT``
on shared storage) uses the file fence only, and refuses ``ledger=`` anything
else. forge's remediation dump requests target TrainJob pods, so their watch
is off by default too (``dump_requests="auto"`` turns it on).

The core of ``reliant_forge.train`` never imports ray; this module does.
"""

from __future__ import annotations

import os
from typing import Any, Dict, Mapping, Optional

import ray.train

from . import _attrs as A
from ._recorded import checkpoint_span, path_bytes
from ._run import Run
from ._run import init as _init

#: The resource attributes a Ray worker's telemetry carries beside the run's.
RAY_CLUSTER_NAME = "ray.cluster.name"
K8S_NAMESPACE_NAME = "k8s.namespace.name"

_SA_NAMESPACE = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

#: The run ``init`` started in this worker process: ``report`` records to it.
_current: Optional[Run] = None


def _namespace(env: Mapping[str, str]) -> str:
    for name in ("K8S_NAMESPACE", "POD_NAMESPACE"):
        ns = env.get(name, "").strip()
        if ns:
            return ns
    try:
        with open(_SA_NAMESPACE, encoding="utf-8") as f:
            return f.read().strip()
    except OSError:
        return ""


def ray_identity(env: Optional[Mapping[str, str]] = None) -> Dict[str, Any]:
    """The run id and resource attributes a Ray worker reports under:
    ``{"run_id": ..., "resource_attributes": {...}}``. ``run_id`` is
    ``FORGE_RUN``, else ``ray:<namespace>/<cluster>``, else None (no
    ``FORGE_RAY_CLUSTER`` or no namespace: ``train.init`` then generates one
    and warns)."""
    env = os.environ if env is None else env
    cluster = env.get("FORGE_RAY_CLUSTER", "").strip()
    ns = _namespace(env)
    attrs: Dict[str, Any] = {}
    if cluster:
        attrs[RAY_CLUSTER_NAME] = cluster
    if ns:
        attrs[K8S_NAMESPACE_NAME] = ns
    run_id = env.get("FORGE_RUN", "").strip() or (f"ray:{ns}/{cluster}" if cluster and ns else None)
    return {"run_id": run_id, "resource_attributes": attrs}


def init(
    run_id: Optional[str] = None,
    attempt: Optional[int] = None,
    world_size: Optional[int] = None,
    rank: Optional[int] = None,
    **kwargs: Any,
) -> Run:
    """``train.init`` for a Ray Train worker: call it in
    ``train_loop_per_worker``. Identity from the arguments, else the env
    forge's ``deploy/ray`` template sets and ``ray.train.get_context()``;
    every other keyword (``total_steps``, ``params``, ``log_rank``,
    ``step_span_every``, ``checkpoint_root``, the providers, …) is
    ``train.init``'s. The ledger fence is not supported for Ray in v1."""
    global _current
    ledger = kwargs.pop("ledger", None)
    if ledger not in (None, "off"):
        raise ValueError(
            f"reliant_forge.train.ray: ledger={ledger!r}: the training-run ledger fence is not supported "
            "for Ray in v1; checkpoints use the file fence (ledger='off')"
        )
    kwargs.setdefault("dump_requests", "off")
    ident = ray_identity()
    if rank is None or world_size is None:
        ctx = ray.train.get_context()
        rank = ctx.get_world_rank() if rank is None else rank
        world_size = ctx.get_world_size() if world_size is None else world_size
    extra = dict(kwargs.pop("resource_attributes", None) or {})
    run = _init(
        run_id=run_id if run_id is not None else ident["run_id"],
        attempt=attempt,
        world_size=world_size,
        rank=rank,
        ledger="off",
        resource_attributes={**ident["resource_attributes"], **extra},
        **kwargs,
    )
    _current = run
    return run


def _uri(checkpoint: Any) -> str:
    """A Ray ``Checkpoint``'s location as a URI: ``file://`` for the local
    filesystem, else the filesystem's scheme (``s3://``, ``gs://``, …)."""
    path = str(checkpoint.path)
    fs = getattr(checkpoint, "filesystem", None)
    kind = str(getattr(fs, "type_name", "local") or "local")
    if kind == "local":
        return "file://" + os.path.abspath(path)
    scheme = {"gcs": "gs"}.get(kind, kind)
    return f"{scheme}://{path.lstrip('/')}"


def _local_dir(checkpoint: Any) -> Optional[str]:
    fs = getattr(checkpoint, "filesystem", None)
    if str(getattr(fs, "type_name", "local") or "local") != "local":
        return None
    return str(checkpoint.path)


def report(
    metrics: Mapping[str, Any],
    checkpoint: Any = None,
    *,
    step: Optional[int] = None,
    run: Optional[Run] = None,
    **kwargs: Any,
) -> None:
    """``ray.train.report(metrics, checkpoint=checkpoint, **kwargs)``, with
    the checkpoint recorded as an ``ml.checkpoint.save`` span on this rank:
    ``ml.checkpoint.step`` (``step``, else ``metrics["step"]``, else the
    step ``run.step`` last timed), ``ml.checkpoint.uri`` (where Ray persisted
    it, read back from ``ray.train.get_checkpoint()``; the reported directory
    when Ray uploads it asynchronously) and ``ml.checkpoint.bytes``. Every
    worker must call it as often as ``ray.train.report``; a report with no
    checkpoint records nothing. ``run`` defaults to the one ``init`` started."""
    if checkpoint is None:
        ray.train.report(dict(metrics), checkpoint=None, **kwargs)
        return
    run = run or _current
    if run is None:
        raise RuntimeError("reliant_forge.train.ray.report: call reliant_forge.train.ray.init() first, or pass run=")
    if step is None:
        raw = metrics.get("step")
        step = int(raw) if isinstance(raw, (int, float)) and not isinstance(raw, bool) else run.last_step
    local = _local_dir(checkpoint)
    size = path_bytes(local) if local else None
    before = ray.train.get_checkpoint()
    with checkpoint_span(run, "save", None, step=step, size=size) as span:
        ray.train.report(dict(metrics), checkpoint=checkpoint, **kwargs)
        persisted = ray.train.get_checkpoint()
        span.set_attribute(A.ML_CHECKPOINT_URI, _uri(persisted if persisted is not None and persisted is not before else checkpoint))
