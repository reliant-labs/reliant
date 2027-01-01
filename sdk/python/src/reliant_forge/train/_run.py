"""The Run handle: step and phase timers, step-keyed scalars, run params,
process-group init and checkpoints, tagged with run, attempt and rank."""

from __future__ import annotations

import logging
import os
import platform
import sys
import time
from contextlib import contextmanager
from typing import Any, Callable, Dict, Iterator, List, Mapping, Optional, Tuple, Union

from opentelemetry.metrics import Observation

from . import _attrs as A
from . import _heartbeat
from ._checkpoint import CheckpointStore, skip_data_range
from ._dump import ATTR_DUMP_FILES, ATTR_DUMP_REQUEST, EVENT_DUMP, Dump, DumpWatcher
from ._dump import config_from_env as dump_config
from ._ledger import config_from_env as ledger_config
from ._identity import Identity, resolve
from ._setup import Instruments, Providers, emit_log, resolve_providers

_SCOPE = "reliant_forge.train"

_log = logging.getLogger("reliant_forge.train")


def _version() -> str:
    from .. import __version__

    return __version__


class Run:
    """One process of one attempt of a training run. Create it with
    ``reliant_forge.train.init()``."""

    def __init__(
        self,
        identity: Identity,
        providers: Providers,
        *,
        mesh: Any = None,
        log_rank: Optional[int] = 0,
        step_span_every: int = 100,
        checkpoint_root: Union[str, os.PathLike, None] = None,
        on_stale: str = "raise",
        ledger: Optional[str] = None,
        dump_requests: Optional[str] = None,
        resource_attributes: Optional[Mapping[str, Any]] = None,
    ) -> None:
        self.identity = identity
        self._providers = providers
        self.mesh = mesh
        self.log_rank = log_rank
        self.step_span_every = max(1, int(step_span_every))
        self._tracer = providers.tracer_provider.get_tracer(_SCOPE, _version())
        self._meter = providers.meter_provider.get_meter(_SCOPE, _version())
        self._logger = providers.logger_provider.get_logger(_SCOPE, version=_version())
        self._instruments = Instruments(self._meter)
        self._run_attrs = {
            **(resource_attributes or {}),
            A.ML_RUN_ID: identity.run_id,
            A.ML_ATTEMPT: identity.attempt,
            A.ML_WORLD_SIZE: identity.world_size,
        }
        self._first_step: Optional[int] = None
        #: The step the last ``run.step`` timed: what an integration that
        #: records a framework's checkpoint (``train.ray.report``) keys it by
        #: when it is not told.
        self.last_step: Optional[int] = None
        self._started = time.monotonic()
        self._productive = 0.0
        self._closed = False
        # The heartbeat (_heartbeat.py): the Unix time of the last beat,
        # observed per rank at every export.
        self._beat = time.time()
        self._beat_attrs = self._point_attrs({A.ML_RANK: identity.rank})
        _heartbeat.register(self._meter, self)
        # Called as each step ends, before its points are recorded: what a
        # comm hook measured during the step (torch.time_ddp_comm).
        self._step_end_hooks: List[Callable[[], None]] = []
        self._checkpoint_root = checkpoint_root
        self._on_stale = on_stale
        # Resolved now, so a bad FORGE_ML_LEDGER fails init, not a save.
        self._ledger = ledger_config(ledger)
        self._checkpoints: Optional[CheckpointStore] = None
        if checkpoint_root:
            # Raise EPOCH now, before the first step: from here on every
            # older attempt's publish is fenced.
            self._checkpoints = self._make_store()
        # Dump requests from forge's remediation executor (_dump.py): watched
        # only inside a pod, resolved now so a bad mode fails init.
        self._dumps: Optional[DumpWatcher] = None
        cfg = dump_config(dump_requests, str(checkpoint_root) if checkpoint_root else None)
        if cfg is not None:
            self._dumps = DumpWatcher(cfg, identity.rank, on_dump=self._record_dump)
            self._dumps.start()

    # -- attributes ----------------------------------------------------------

    def _with_run(self, signal: str, attrs: Mapping[str, Any]) -> Dict[str, Any]:
        if signal in self._providers.with_resource:
            return dict(attrs)
        return {**self._run_attrs, **attrs}

    def _span_attrs(self, extra: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
        return self._with_run("trace", {A.ML_RANK: self.identity.rank, **(extra or {})})

    def _point_attrs(self, extra: Optional[Mapping[str, Any]] = None) -> Dict[str, Any]:
        return self._with_run("metrics", dict(extra or {}))

    def _log_attrs(self, extra: Mapping[str, Any]) -> Dict[str, Any]:
        return self._with_run("logs", {A.ML_RANK: self.identity.rank, **extra})

    @property
    def is_log_rank(self) -> bool:
        return self.log_rank is None or self.log_rank == self.identity.rank

    # -- steps ---------------------------------------------------------------

    @contextmanager
    def step(self, step: int) -> Iterator[None]:
        """Time one training step. On exit: ``ml.train.step.duration`` (no
        phase), ``ml.train.rank.step.duration{ml.rank}`` and the
        ``ml.train.step{ml.rank}`` gauge. The first step of the attempt and
        every ``step_span_every``-th also get an ``ml.train.step`` span."""
        step = int(step)
        first = self._first_step is None
        if first:
            self._first_step = step
        self.last_step = step
        traced = first or step % self.step_span_every == 0
        self._beat = time.time()
        start = time.perf_counter()
        try:
            if traced:
                with self._tracer.start_as_current_span(
                    A.SPAN_TRAIN_STEP, attributes=self._span_attrs({A.ML_TRAIN_STEP: step})
                ):
                    yield
            else:
                yield
        finally:
            dur = time.perf_counter() - start
            self._beat = time.time()
            self._productive += dur
            for hook in self._step_end_hooks:
                try:
                    hook()
                except Exception:  # pragma: no cover - telemetry never fails a step
                    _log.warning("reliant_forge.train: a step-end hook failed", exc_info=True)
            inst = self._instruments
            inst.step_duration.record(dur, self._point_attrs())
            inst.rank_step_duration.record(dur, self._point_attrs({A.ML_RANK: self.identity.rank}))
            inst.step.set(step, self._point_attrs({A.ML_RANK: self.identity.rank}))

    def steps(self, start: int, stop: int) -> Iterator[int]:
        """``for step in run.steps(start, stop):`` — each step in
        ``[start, stop)`` timed as ``run.step(step)``."""
        for s in range(int(start), int(stop)):
            with self.step(s):
                yield s

    @contextmanager
    def phase(self, name: str) -> Iterator[None]:
        """Time one phase of a step: ``ml.train.step.duration{ml.step.phase}``,
        and for data_wait and comm_exposed also
        ``ml.train.rank.step.duration{ml.rank, ml.step.phase}``. ``name`` is
        one of data_wait, forward, backward, optimizer, comm_exposed,
        checkpoint, eval, other. Time a collective the rank waits on
        (``dist.all_reduce``, a barrier) as comm_exposed: the control plane
        judges a straggler by each rank's step time less it. Entering and
        leaving a phase beat the heartbeat."""
        if name not in A.PHASES:
            raise ValueError(f"unknown ml.step.phase {name!r}; one of {sorted(A.PHASES)}")
        self._beat = time.time()
        start = time.perf_counter()
        try:
            yield
        finally:
            self._beat = time.time()
            self._record_phase(name, time.perf_counter() - start)

    def record_phase(self, name: str, seconds: float) -> None:
        """Record a phase timed elsewhere (a framework callback, a comm hook)
        exactly as ``run.phase(name)`` records one it timed. It also beats the
        heartbeat."""
        if name not in A.PHASES:
            raise ValueError(f"unknown ml.step.phase {name!r}; one of {sorted(A.PHASES)}")
        self._beat = time.time()
        self._record_phase(name, float(seconds))

    def _record_phase(self, name: str, seconds: float) -> None:
        inst = self._instruments
        inst.step_duration.record(seconds, self._point_attrs({A.ML_STEP_PHASE: name}))
        if name in A.RANK_PHASES:
            inst.rank_step_duration.record(
                seconds, self._point_attrs({A.ML_RANK: self.identity.rank, A.ML_STEP_PHASE: name})
            )

    def heartbeat(self) -> None:
        """Beat this rank's heartbeat (``ml.train.heartbeat``) now. Steps,
        phases and checkpoint stages beat on their own; call this inside
        anything that can run longer than the hang threshold without one (a
        long evaluation loop, data preparation between steps), or the control
        plane reads the rank as hung. Costs one ``time.time()``."""
        self._beat = time.time()

    def _heartbeat_observations(self) -> List[Observation]:
        if self._closed:
            return []
        return [Observation(self._beat, self._beat_attrs)]

    def log(self, step: int, scalars: Optional[Mapping[str, float]] = None, /, **kw: float) -> None:
        """Record step-keyed scalars (``loss``, ``grad_norm``, ``lr``, …) as one
        ``ml.train.step`` log record from the logging rank. Names that are not
        Python identifiers (``train/loss``) go in the ``scalars`` mapping."""
        if not self.is_log_rank:
            return
        body: Dict[str, float] = {}
        for k, v in {**(scalars or {}), **kw}.items():
            try:
                body[str(k)] = float(v)
            except (TypeError, ValueError):
                continue
        emit_log(self._logger, A.EVENT_TRAIN_STEP, body, self._log_attrs({A.ML_TRAIN_STEP: int(step)}))

    def _record_dump(self, dump: Dump) -> None:
        """One ``ml.attempt.dump`` log record per handled dump request, from
        every rank (each dumps its own process)."""
        emit_log(
            self._logger,
            EVENT_DUMP,
            {"request": dump.request, "files": list(dump.files)},
            self._log_attrs({ATTR_DUMP_REQUEST: dump.request, ATTR_DUMP_FILES: list(dump.files)}),
        )

    def add_tokens(self, n: int) -> None:
        self._instruments.tokens.add(int(n), self._point_attrs())

    def add_samples(self, n: int) -> None:
        self._instruments.samples.add(int(n), self._point_attrs())

    def set_total_steps(self, n: int) -> None:
        self._instruments.steps_total.set(int(n), self._point_attrs())

    def goodput(self) -> float:
        """Informational only, never exported: the share of this process's
        wall time since ``init`` spent inside ``run.step``. The control plane
        computes the real, time-based goodput from the exported inputs."""
        wall = time.monotonic() - self._started
        return self._productive / wall if wall > 0 else 0.0

    # -- params --------------------------------------------------------------

    def params(self, params: Optional[Mapping[str, Any]] = None, /, **kw: Any) -> None:
        """Emit the ``ml.run.params`` log record for this rank: the user's
        params, world size, framework versions and the mesh (sizes as
        ``mesh.<dim>``, this rank's coordinates as ``mesh.coord.<dim>``)."""
        body: Dict[str, Any] = {"world_size": self.identity.world_size, "python.version": platform.python_version()}
        if "torch" in sys.modules:
            body["torch.version"] = str(getattr(sys.modules["torch"], "__version__", ""))
        if "transformers" in sys.modules:
            body["transformers.version"] = str(getattr(sys.modules["transformers"], "__version__", ""))
        for mod in ("lightning", "pytorch_lightning"):
            if mod in sys.modules:
                body["lightning.version"] = str(getattr(sys.modules[mod], "__version__", ""))
                break
        if "ray" in sys.modules:
            body["ray.version"] = str(getattr(sys.modules["ray"], "__version__", ""))
        body.update(_mesh_fields(self.mesh, self.identity.rank))
        for k, v in {**(params or {}), **kw}.items():
            body[str(k)] = v if isinstance(v, (bool, int, float, str)) else str(v)
        emit_log(self._logger, A.EVENT_RUN_PARAMS, body, self._log_attrs({}))

    # -- process group -------------------------------------------------------

    def init_process_group(self, **kwargs: Any) -> None:
        """``torch.distributed.init_process_group(**kwargs)`` inside an
        ``ml.attempt.init`` span (attribute ``ml.attempt.init.backend``)."""
        import torch.distributed as dist

        backend = kwargs.get("backend")
        attrs = self._span_attrs({A.ML_ATTEMPT_INIT_BACKEND: str(backend) if backend else "default"})
        with self._tracer.start_as_current_span(A.SPAN_ATTEMPT_INIT, attributes=attrs) as span:
            dist.init_process_group(**kwargs)
            span.set_attribute(A.ML_ATTEMPT_INIT_BACKEND, str(dist.get_backend()))
        rank, world = dist.get_rank(), dist.get_world_size()
        if (rank, world) != (self.identity.rank, self.identity.world_size):
            raise RuntimeError(
                f"torch.distributed says rank {rank} of {world}, but init() resolved rank "
                f"{self.identity.rank} of {self.identity.world_size}: set RANK/WORLD_SIZE or pass them to init()"
            )

    # -- checkpoints ---------------------------------------------------------

    @property
    def skip_data(self) -> Optional[Tuple[int, int]]:
        """The steps whose data this attempt skips, ``(from, to)``: after
        resuming from the checkpoint at step ``from``, advance the data
        iterator past what steps from+1 through ``to`` consumed, then train on.
        Set by ML remediation's rewind past a loss spike
        (``FORGE_SKIP_DATA``, for the attempt ``FORGE_RESUME_ATTEMPT``
        names); None otherwise."""
        return skip_data_range(self.identity.attempt)

    def _make_store(self) -> CheckpointStore:
        return CheckpointStore(
            self._checkpoint_root,  # type: ignore[arg-type]
            self,
            attempt_dir=os.environ.get("FORGE_CHECKPOINT_DIR") or None,
            on_stale=self._on_stale,
            ledger=self._ledger,
        )

    @property
    def checkpoints(self) -> CheckpointStore:
        """The fenced checkpoint store under ``FORGE_CHECKPOINT_ROOT`` (or
        ``init(checkpoint_root=)``)."""
        if self._checkpoints is None:
            raise RuntimeError(
                "no checkpoint root: set FORGE_CHECKPOINT_ROOT or pass checkpoint_root= to train.init()"
            )
        return self._checkpoints

    # -- lifecycle -----------------------------------------------------------

    def flush(self, timeout_millis: int = 30_000) -> None:
        for p in (self._providers.tracer_provider, self._providers.meter_provider, self._providers.logger_provider):
            fn = getattr(p, "force_flush", None)
            if fn is not None:
                try:
                    fn(timeout_millis)
                except TypeError:  # pragma: no cover - signature differences
                    fn()

    def close(self) -> None:
        """Record the attempt's end on the ledger (when one is configured),
        flush, then shut down the providers ``init`` built (not the app's)."""
        self._close("completed", "")

    def _close(self, exit_kind: str, exit_detail: str) -> None:
        if self._closed:
            return
        self._closed = True
        if self._dumps is not None:
            self._dumps.stop()
        if self._checkpoints is not None:
            self._checkpoints.end(exit_kind, exit_detail)
        self.flush()
        for p in self._providers.owned:
            p.shutdown()

    def __enter__(self) -> "Run":
        return self

    def __exit__(self, exc_type: Any, exc: Any, tb: Any) -> None:
        if exc_type is None:
            self.close()
        else:
            self._close("exception", f"{exc_type.__name__}: {exc}")


def _mesh_fields(mesh: Any, rank: int) -> Dict[str, Any]:
    """``mesh.<dim>`` sizes and ``mesh.coord.<dim>`` coordinates from a dict of
    sizes (row-major: the last dimension varies fastest) or a torch
    DeviceMesh."""
    if mesh is None:
        return {}
    out: Dict[str, Any] = {}
    names = getattr(mesh, "mesh_dim_names", None)
    if names is not None:  # torch DeviceMesh
        coord = mesh.get_coordinate() or []
        for i, n in enumerate(names):
            out[f"mesh.{n}"] = int(mesh.size(i))
            if i < len(coord):
                out[f"mesh.coord.{n}"] = int(coord[i])
        return out
    sizes = {str(k): int(v) for k, v in dict(mesh).items()}
    rem = rank
    coords: Dict[str, int] = {}
    for n in reversed(list(sizes)):
        coords[n] = rem % sizes[n]
        rem //= sizes[n]
    for n in sizes:
        out[f"mesh.{n}"] = sizes[n]
        out[f"mesh.coord.{n}"] = coords[n]
    return out


def init(
    run_id: Optional[str] = None,
    attempt: Optional[int] = None,
    world_size: Optional[int] = None,
    rank: Optional[int] = None,
    mesh: Any = None,
    params: Optional[Mapping[str, Any]] = None,
    configure: bool = True,
    *,
    total_steps: Optional[int] = None,
    checkpoint_root: Union[str, os.PathLike, None] = None,
    log_rank: Optional[int] = 0,
    step_span_every: int = 100,
    on_stale: str = "raise",
    ledger: Optional[str] = None,
    dump_requests: Optional[str] = None,
    tracer_provider: Any = None,
    meter_provider: Any = None,
    logger_provider: Any = None,
    resource_attributes: Optional[Mapping[str, Any]] = None,
) -> Run:
    """Start telemetry for this process of a training run.

    Identity comes from the arguments, else the env a forge training template
    sets (``FORGE_RUN``, ``FORGE_ATTEMPT`` / ``FORGE_RESTART_ATTEMPT``,
    ``RANK``, ``WORLD_SIZE``, ``LOCAL_RANK``) or torch.distributed. With
    ``configure`` and no global providers, OTel providers are built from the
    OTEL_* env with the run on the resource. ``checkpoint_root`` (default
    ``FORGE_CHECKPOINT_ROOT``) enables ``run.checkpoints`` and raises EPOCH to
    this attempt. ``params`` or ``mesh`` emit ``ml.run.params`` right away.
    ``log_rank`` is the rank that emits step scalars (None: every rank).
    ``ledger`` (``auto``, ``required`` or ``off``; default
    ``FORGE_ML_LEDGER``, else ``auto``) says how checkpoints use the
    training-run ledger when ``FORGE_ML_LEDGER_URL`` and
    ``FORGE_ML_LEDGER_TOKEN_FILE`` configure one. ``dump_requests`` (``auto``
    or ``off``; default ``FORGE_ML_DUMP_REQUESTS``, else ``auto``) watches
    this pod's Events for forge's remediation executor's dump requests and
    dumps the stacks and the NCCL flight recorder when one arrives (only
    inside a Kubernetes pod; see ``reliant_forge.train._dump``).
    ``resource_attributes`` are more attributes that name where the run
    executes (``train.ray`` passes ``ray.cluster.name`` and
    ``k8s.namespace.name``): they go on the resource with the run's three,
    or on every point, span and log record when the app owns the providers."""
    ident = resolve(run_id=run_id, attempt=attempt, world_size=world_size, rank=rank)
    resource = {
        **(resource_attributes or {}),
        A.ML_RUN_ID: ident.run_id,
        A.ML_ATTEMPT: ident.attempt,
        A.ML_WORLD_SIZE: ident.world_size,
    }
    providers = resolve_providers(resource, configure, tracer_provider, meter_provider, logger_provider)
    if checkpoint_root is None:
        checkpoint_root = os.environ.get("FORGE_CHECKPOINT_ROOT") or None
    run = Run(
        ident,
        providers,
        mesh=mesh,
        log_rank=log_rank,
        step_span_every=step_span_every,
        checkpoint_root=checkpoint_root,
        on_stale=on_stale,
        ledger=ledger,
        dump_requests=dump_requests,
        resource_attributes=resource_attributes,
    )
    if total_steps is not None:
        run.set_total_steps(total_steps)
    if params is not None or mesh is not None:
        run.params(params or {})
    return run
