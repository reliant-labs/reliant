"""Fenced, sharded checkpoints on a shared POSIX filesystem (slice-T contract §4).

Layout under the root (``FORGE_CHECKPOINT_ROOT``)::

    EPOCH                               highest attempt that has started; only increases
    EPOCH.lock                          stable cross-host advisory-lock inode
    published.lock                      serializes every change to published/ (a record's
                                        create or replace, or its move to orphaned/)
    rewinds/attempt-<n>.json            a rewind's boundary {"attempt", "step"}: no attempt
                                        resumes an earlier attempt's checkpoint past it
    orphaned/step-<k>.json              records never resumed (a superseded claim, or
                                        discarded by a rewind)
    attempt-<n>/step-<k>/
      shard-<rank>.reserved               exclusive, permanent save reservation
      shard-<rank>.pt  shard-<rank>.done   .done = {"sha256", "bytes"}, written after the shard is fsynced
      manifest.json                        written LAST by rank 0 once every .done exists
    published/step-<k>.json             {"attempt", "step", "manifest", "manifest_digest"}

An attempt writes only under its own ``attempt-<n>/``. Publishing is an
exclusive create of ``published/step-<k>.json``, done only while ``EPOCH`` still
equals the attempt and the manifest lists every rank's durable shard; otherwise
the save stays an orphan, its span carries ``ml.checkpoint.fenced = true`` and
``StaleAttemptError`` is raised (or logged). Resume reads only ``published/``.

Limitation: the EPOCH check and the exclusive create are two operations, so
the file fence is best-effort across hosts.

THE LEDGER FENCE (forge docs/proposals/ml-training-ledger.md). When a ledger
is configured (``FORGE_ML_LEDGER_URL`` and ``FORGE_ML_LEDGER_TOKEN_FILE``, and
``FORGE_ML_LEDGER`` is not ``off``), the durable fence is the control plane's:

- **Storage is isolated per process-group incarnation.** Each incarnation
  writes under ``attempt-<n>/phase-<hex phase key>/incarnation-<128-bit hex>/``
  (reservations, shards, ``.done`` markers and the manifest), so a replacement
  group of the same attempt never collides with, or consumes, its
  predecessor's files. Rank 0 draws the incarnation and every rank agrees on
  it before reserving a shard.
- **Rank 0 begins the attempt** (``BeginMlAttempt``) when the store is built
  and gets an epoch; every older incarnation's publish is refused from then on.
- **A publish is the ledger's decision**: after the file EPOCH check,
  ``PublishMlCheckpoint`` presents the epoch and is accepted only while it is
  current. The ``published/step-<k>.json`` record is then a local cache.
- **An unreachable ledger never stops training**: past
  ``FORGE_ML_LEDGER_TIMEOUT`` the save publishes through the file fence,
  records a claim under ``pending/``, and reports it at the next contact (a
  claim from a superseded attempt is moved to ``orphaned/`` and never
  resumed). ``FORGE_ML_LEDGER=required`` refuses to fall back
  (``LedgerUnavailableError``).
- **Resume is bound to this run's own storage** (decision 8, option c): a
  candidate (the checkpoint the ledger hands out, or a record on disk) is used
  only when its manifest and every shard lie inside this checkpoint root, the
  manifest has the recorded digest and every shard's sha256 matches the
  manifest. Anything else is refused with a warning, and resume falls back to
  the newest candidate that passes. ``FORGE_CHECKPOINT_DIR`` must lie inside
  the root.

Without a ledger configured, or with ``off``, the layout and behaviour above
the ledger section are exactly as before.
"""

from __future__ import annotations

import hashlib
import io
import json
import logging
import os
import pickle
import platform
import re
import sys
import time
import uuid
from contextlib import contextmanager
from dataclasses import dataclass
from pathlib import Path
import urllib.parse
from typing import Any, Callable, Dict, Iterator, List, Mapping, Optional, Tuple, Union

from opentelemetry.trace import Status, StatusCode

from . import _attrs as A
from . import _ledger as L
from ._identity import dist_if_initialized

_log = logging.getLogger("reliant_forge.train")

_STEP_FILE = re.compile(r"^step-(\d+)\.json$")

#: The phase key of a run with no declared phases (control-plane
#: mltraining.PhaseKey).
PHASE_KEY = "train"
_INCARNATION = re.compile(r"^[0-9a-f]{32}$")
#: How long a save spends re-trying Begin, and an attempt's end, when the
#: ledger was unreachable: off the step loop's critical path as far as it can.
_SHORT_BUDGET = 5.0


class CheckpointError(Exception):
    """A checkpoint could not be saved or loaded."""


class StaleAttemptError(CheckpointError):
    """A newer attempt has started (EPOCH moved past this one), so this
    attempt's checkpoint was not published."""


class IncompleteCheckpointError(CheckpointError):
    """Not every rank's shard became durable in time, so the checkpoint was
    not published."""


class LedgerUnavailableError(CheckpointError):
    """``FORGE_ML_LEDGER=required`` and the ledger could not decide the
    publish, so the checkpoint was left unpublished. Training may continue to
    its next save."""


@dataclass(frozen=True)
class PublishedCheckpoint:
    """A published checkpoint: the step, the attempt that wrote it, and its
    manifest."""

    step: int
    attempt: int
    manifest_path: Path
    manifest_digest: str
    manifest: Dict[str, Any]

    @property
    def directory(self) -> Path:
        return self.manifest_path.parent

    def shard_path(self, rank: int) -> Path:
        for s in self.manifest["shards"]:
            if s["rank"] == rank:
                return self.directory / s["file"]
        raise CheckpointError(f"checkpoint step {self.step} has no shard for rank {rank}")


@dataclass(frozen=True)
class SaveResult:
    step: int
    path: Path
    bytes: int
    #: True once published; False when fenced or incomplete; None on ranks
    #: other than 0, which do not publish.
    published: Optional[bool]
    fenced: bool = False
    manifest_digest: Optional[str] = None
    #: What fenced the publish: "ledger", "file" (the file fence, a ledger
    #: configured but unreachable, or none configured), or None when this
    #: rank does not know (ranks other than 0 without a process group).
    fence: Optional[str] = None


Writer = Callable[[io.BufferedWriter], None]


def _fsync_dir(path: Path) -> None:
    try:
        fd = os.open(path, os.O_RDONLY)
    except OSError:  # pragma: no cover - platforms without directory fds
        return
    try:
        os.fsync(fd)
    except OSError:  # pragma: no cover
        pass
    finally:
        os.close(fd)


def _atomic_write(path: Path, data: bytes) -> None:
    """Write ``data`` to ``path`` through a unique temp file, fsync it, then
    rename it into place."""
    tmp = path.with_name(f".{path.name}.{uuid.uuid4().hex}.tmp")
    with open(tmp, "wb") as f:
        f.write(data)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, path)
    _fsync_dir(path.parent)


def _digest(data: bytes) -> str:
    return "sha256:" + hashlib.sha256(data).hexdigest()


def _serialize(state: Any, f) -> str:
    """Write ``state`` to ``f``; return the format recorded in the manifest."""
    if isinstance(state, (bytes, bytearray, memoryview)):
        f.write(state)
        return "bytes"
    if callable(state):
        state(f)
        return "custom"
    if "torch" in sys.modules:
        import torch

        torch.save(state, f)
        return "torch"
    pickle.dump(state, f, protocol=pickle.HIGHEST_PROTOCOL)
    return "pickle"


def _deserialize(fmt: str, data: bytes, **torch_load_kwargs: Any) -> Any:
    if fmt in ("bytes", "custom"):
        return data
    if fmt == "torch":
        import torch

        kw = {"map_location": "cpu", "weights_only": False}
        kw.update(torch_load_kwargs)
        return torch.load(io.BytesIO(data), **kw)
    if fmt == "pickle":
        return pickle.loads(data)
    raise CheckpointError(f"unknown shard format {fmt!r}")


def _broadcast_json(dist: Any, value: Any) -> Any:
    """Rank 0's ``value`` on every rank, as JSON in a uint8 tensor (no
    pickling and no numpy, which broadcast_object_list needs)."""
    import torch

    device = "cpu"
    if str(dist.get_backend()) == "nccl":  # pragma: no cover - needs GPUs
        device = f"cuda:{torch.cuda.current_device()}"
    data = json.dumps(value).encode() if dist.get_rank() == 0 else b""
    size = torch.tensor([len(data)], dtype=torch.int64, device=device)
    dist.broadcast(size, src=0)
    buf = torch.zeros(int(size.item()), dtype=torch.uint8, device=device)
    if data:
        buf.copy_(torch.frombuffer(bytearray(data), dtype=torch.uint8))
    dist.broadcast(buf, src=0)
    out = json.loads(bytes(buf.cpu().tolist()).decode())
    return tuple(out) if isinstance(out, list) else out


class CheckpointStore:
    """Fenced, sharded checkpoints for one attempt under ``root``. Get one
    from ``Run.checkpoints``; constructing it raises ``EPOCH`` to the attempt."""

    def __init__(
        self,
        root: Union[str, os.PathLike],
        run: Any,
        *,
        attempt_dir: Union[str, os.PathLike, None] = None,
        on_stale: str = "raise",
        barrier_timeout: float = 600.0,
        poll_interval: float = 0.05,
        ledger: Optional[L.Config] = None,
        ledger_client: Optional[L.Client] = None,
    ) -> None:
        if on_stale not in ("raise", "log"):
            raise ValueError("on_stale must be 'raise' or 'log'")
        self.root = Path(root)
        self._run = run
        self.attempt = run.identity.attempt
        self._base_dir = Path(attempt_dir) if attempt_dir else self.root / f"attempt-{self.attempt}"
        self.published_dir = self.root / "published"
        self.on_stale = on_stale
        self.barrier_timeout = barrier_timeout
        self.poll_interval = poll_interval
        self.root.mkdir(parents=True, exist_ok=True)
        self.published_dir.mkdir(exist_ok=True)
        self._base_dir.mkdir(parents=True, exist_ok=True)
        self.raise_epoch()

        # The ledger (module docstring). Inert unless configured.
        self._ledger = ledger if ledger is not None else L.config_from_env()
        self._client: Optional[L.Client] = None
        self.incarnation: Optional[str] = None
        self._incarnation_agreed = False
        self._ledger_epoch: Optional[int] = None
        self._ledger_resume: Optional[L.ResumePoint] = None
        self._superseded: Optional[str] = None
        self._degraded_warned = False
        # Resume verification, cached by (manifest path, digest): a manifest
        # is hashed once, and a refused candidate is logged once.
        self._verified_manifests: set = set()
        self._refused_manifests: Dict[Tuple[str, str], str] = {}
        self._refused_logged: set = set()
        # Rewinds' boundaries (after the caches above: the boundary's
        # checkpoint is verified as resume verifies one).
        self._rewinds = self._rewind_boundaries()
        if self._rewinds and run.identity.rank == 0:
            self._orphan_rewound()
        if self._ledger.configured:
            self._client = ledger_client or L.Client(self._ledger)
            env_inc = os.environ.get("FORGE_INCARNATION", "").strip().lower()
            if env_inc:
                if not _INCARNATION.match(env_inc):
                    raise ValueError(f"FORGE_INCARNATION={env_inc!r} is not 32 lowercase hex digits")
                self.incarnation = env_inc
            elif run.identity.rank == 0:
                self.incarnation = uuid.uuid4().hex
            if not self._inside_root(self._base_dir):
                raise ValueError(
                    f"FORGE_CHECKPOINT_DIR ({self._base_dir}) is outside the checkpoint root ({self.root}): with "
                    "a ledger, resume is bound to the run's own root, so a checkpoint there could never resume"
                )
            if run.identity.rank == 0:
                self._begin(self._ledger.timeout)

    # -- the storage prefix --------------------------------------------------

    @property
    def ledger_active(self) -> bool:
        """A ledger is configured and not ``off``: storage is isolated per
        incarnation and publishes go through the ledger when it answers."""
        return self._client is not None

    @property
    def ledger_epoch(self) -> Optional[int]:
        """This incarnation's ledger epoch; None without a ledger, on ranks
        other than 0, or while the ledger has not answered."""
        return self._ledger_epoch

    @property
    def attempt_dir(self) -> Path:
        """Where this incarnation writes: ``attempt-<n>/`` (or
        ``FORGE_CHECKPOINT_DIR``), and with a ledger
        ``…/phase-<hex>/incarnation-<hex>/`` beneath it."""
        if not self.ledger_active:
            return self._base_dir
        if self.incarnation is None:
            raise CheckpointError(
                f"rank {self._run.identity.rank} does not know rank 0's incarnation: with a ledger configured "
                "and no torch.distributed process group, set FORGE_INCARNATION (32 hex digits, the same on "
                "every rank of this process group)"
            )
        return self._base_dir / f"phase-{PHASE_KEY.encode().hex()}" / f"incarnation-{self.incarnation}"

    def _agree_incarnation(self, dist: Any) -> None:
        """Every rank takes rank 0's incarnation before reserving a shard.
        Collective under a process group: call it from every rank."""
        if not self.ledger_active or self._incarnation_agreed:
            return
        if dist is not None and dist.get_world_size() > 1:
            got = _broadcast_json(dist, self.incarnation if dist.get_rank() == 0 else None)
            if not isinstance(got, str) or not _INCARNATION.match(got):
                raise CheckpointError("rank 0 has no incarnation to agree on")
            self.incarnation = got
        self._incarnation_agreed = True

    # -- the ledger ------------------------------------------------------------

    def _uri(self, path: Path) -> str:
        return Path(os.path.abspath(path)).as_uri()

    def _degrade(self, why: str) -> None:
        if not self._degraded_warned:
            self._degraded_warned = True
            _log.warning(
                "reliant_forge.train: the training-run ledger is unreachable (%s); checkpoints are fenced by "
                "the file fence and recorded as unfenced until it answers", why,
            )

    def _begin(self, budget: float) -> bool:
        """Rank 0: begin this incarnation on the ledger. True once it has an
        epoch (or is known superseded)."""
        if self._client is None or self._ledger_epoch is not None or self._superseded:
            return True
        ident = self._run.identity
        try:
            got = self._client.begin(
                run_id=ident.run_id, phase_key=PHASE_KEY, attempt=self.attempt,
                incarnation=self.incarnation or "", world_size=ident.world_size,
                holder=os.environ.get("HOSTNAME", "") or platform.node(),
                project=os.environ.get("POD_NAMESPACE", ""), checkpoint_root=self._uri(self.root),
                budget=budget,
            )
        except L.LedgerRefused as e:
            self._superseded = f"attempt {self.attempt} is superseded on the ledger ({e.reason}): {e}"
            _log.warning("reliant_forge.train: %s", self._superseded)
            return True
        except L.LedgerUnreachable as e:
            self._degrade(str(e))
            return False
        self._ledger_epoch, self._ledger_resume = got.epoch, got.resume
        self._report_pending()
        return True

    def _report_pending(self) -> None:
        """Rank 0, after the ledger answered: report each file-fenced claim
        (``pending/``). A claim the ledger records as orphaned, or one whose
        step another publish holds, leaves ``published/`` for ``orphaned/``
        so resume never picks it."""
        pending = self.root / "pending"
        if self._client is None or not pending.is_dir():
            return
        ident = self._run.identity
        for p in sorted(pending.iterdir()):
            if not _STEP_FILE.match(p.name):
                continue
            try:
                c = json.loads(p.read_text())
                status = self._client.publish(
                    run_id=ident.run_id, phase_key=PHASE_KEY, step=int(c["step"]), attempt=int(c["attempt"]),
                    epoch=None, incarnation=str(c.get("incarnation", "")), manifest_digest=c["manifest_digest"],
                    uri=c["uri"], nbytes=int(c.get("bytes", 0)), world_size=int(c.get("world_size", 0)),
                    fence=L.FENCE_FILE, budget=_SHORT_BUDGET,
                )
                orphaned = status == L.STATUS_ORPHANED
            except L.LedgerRefused:
                orphaned = True
            except L.LedgerUnreachable:
                return  # keep every claim for the next contact
            except (OSError, ValueError, KeyError) as e:
                _log.warning("skipping unreadable checkpoint claim %s: %s", p, e)
                continue
            if orphaned:
                self._orphan(p.name, c.get("manifest_digest"))
            p.unlink(missing_ok=True)

    def _orphan(self, name: str, manifest_digest: Optional[str]) -> None:
        rec = self.published_dir / name
        with self._records_lock():
            try:
                if self._read_record(rec).get("manifest_digest") != manifest_digest:
                    return  # the record on disk is another publish's
            except (OSError, ValueError):
                return
            dest = self.root / "orphaned"
            dest.mkdir(exist_ok=True)
            os.replace(rec, dest / name)
            _fsync_dir(self.published_dir)

    @contextmanager
    def _records_lock(self) -> Iterator[None]:
        """Serializes every change to ``published/``: a publish record's
        create or replace (``_write_record``) and a record's move to
        ``orphaned/``, so the record a mover inspected is the one it moves.
        An advisory lock on the stable inode ``published.lock``; like
        ``EPOCH.lock``, it needs a shared filesystem with cross-host advisory
        locks."""
        import fcntl

        with open(self.root / "published.lock", "a+b") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            try:
                yield
            finally:
                fcntl.flock(lock, fcntl.LOCK_UN)

    def _read_record(self, path: Path) -> Dict[str, Any]:
        """A publish record, as JSON."""
        return json.loads(path.read_text())

    # -- rewinds' boundaries -------------------------------------------------

    def _rewind_boundaries(self) -> List[Tuple[int, int]]:
        """``(first attempt, step)`` of every ML remediation rewind of this
        run: the one this attempt runs under (``FORGE_RESUME_ATTEMPT`` and the
        step of the checkpoint ``FORGE_RESUME_FROM`` names), persisted under
        ``rewinds/`` the first time an attempt at or after it starts, and the
        ones persisted before. A rewind discarded every checkpoint an earlier
        attempt published past its step (the ledger orphaned them), so its
        boundary holds for every later attempt, even one that no longer has
        the rewind's env (a ConfigMap replaced by the next rewind)."""
        out: List[Tuple[int, int]] = []
        rewinds = self.root / "rewinds"
        mine = self._env_rewind_boundary(rewinds)
        if mine is not None:
            out.append(mine)
            rewinds.mkdir(exist_ok=True)
            path = rewinds / f"attempt-{mine[0]}.json"
            if not path.exists():
                _atomic_write(path, json.dumps({"attempt": mine[0], "step": mine[1]}).encode())
        for path in sorted(rewinds.glob("attempt-*.json")) if rewinds.is_dir() else []:
            try:
                b = json.loads(path.read_text())
                out.append((int(b["attempt"]), int(b["step"])))
            except (OSError, ValueError, KeyError, TypeError) as e:
                _log.warning("reliant_forge.train: skipping unreadable rewind boundary %s: %s", path, e)
        return sorted(set(out))

    def _env_rewind_boundary(self, rewinds: Path) -> Optional[Tuple[int, int]]:
        """The boundary of the rewind whose env this attempt has, None
        without one, for an attempt before it, or once persisted (the
        persisted one is read instead). Its checkpoint must pass the checks
        resume makes with a ledger (``_verified``: the manifest and every
        shard inside this checkpoint root, every shard's sha256 as the
        manifest records) before anything is persisted or orphaned: a
        checkpoint that fails is refused with a warning, and ``published/``
        and ``rewinds/`` are left as they are."""
        raw = os.environ.get("FORGE_RESUME_ATTEMPT", "").strip()
        override = os.environ.get("FORGE_RESUME_FROM", "").strip()
        if not raw or not override:
            return None
        try:
            first = int(raw)
        except ValueError:
            raise ValueError(f"FORGE_RESUME_ATTEMPT={raw!r} is not an integer") from None
        if self.attempt < first or (rewinds / f"attempt-{first}.json").exists():
            return None
        try:
            step = self._verified(self._read_published(Path(override))).step
        except (OSError, ValueError, KeyError, CheckpointError) as e:
            _log.warning("reliant_forge.train: refusing the rewind's checkpoint FORGE_RESUME_FROM=%s (%s): "
                         "no rewind boundary is recorded and no checkpoint is orphaned", override, e)
            return None
        return first, step

    def _discarded(self, attempt: int, step: int) -> bool:
        """Whether a rewind discarded the checkpoint ``attempt`` published at
        ``step``: an attempt before the rewind's, past its checkpoint."""
        return any(attempt < first and step > at for first, at in self._rewinds)

    def _orphan_rewound(self) -> None:
        """Rank 0: move the records of the checkpoints a rewind discarded
        from ``published/`` to ``orphaned/``, so no attempt resumes from
        them and the rewound attempt may save those steps again. Each record
        is read, judged and moved under ``_records_lock``, the lock every
        publish takes: a newer attempt's record published under the same
        step's name, even by an attempt that began after this one, is either
        not there yet or is the record judged (and a newer attempt's is
        never discarded), so it is never moved."""
        for p in sorted(self.published_dir.iterdir()):
            if not _STEP_FILE.match(p.name):
                continue
            with self._records_lock():
                try:
                    rec = self._read_record(p)
                    discarded = self._discarded(int(rec["attempt"]), int(rec["step"]))
                except (OSError, ValueError, KeyError, TypeError):
                    continue
                if not discarded:
                    continue
                dest = self.root / "orphaned"
                dest.mkdir(exist_ok=True)
                os.replace(p, dest / p.name)
                _fsync_dir(self.published_dir)
            _log.info("reliant_forge.train: checkpoint step %s of attempt %s was discarded by a rewind; "
                      "moved its record to %s", rec["step"], rec["attempt"], dest)

    def end(self, exit_kind: str, exit_detail: str = "", end_step: Optional[int] = None) -> None:
        """Rank 0: record how this incarnation ended (evidence for the end
        reason). Best effort, a few seconds at most; never raises."""
        if self._client is None or self._run.identity.rank != 0:
            return
        try:
            self._client.end(
                run_id=self._run.identity.run_id, phase_key=PHASE_KEY, attempt=self.attempt,
                epoch=self._ledger_epoch, incarnation=self.incarnation or "", exit_kind=exit_kind,
                exit_detail=exit_detail, end_step=end_step, budget=_SHORT_BUDGET,
            )
        except (L.LedgerRefused, L.LedgerUnreachable) as e:
            _log.debug("reliant_forge.train: ending the attempt on the ledger: %s", e)

    # -- EPOCH ---------------------------------------------------------------

    @property
    def _epoch_path(self) -> Path:
        return self.root / "EPOCH"

    def epoch(self) -> int:
        """The highest attempt that has started, 0 when none has."""
        try:
            return int(self._epoch_path.read_text().strip() or 0)
        except FileNotFoundError:
            return 0

    def raise_epoch(self) -> int:
        """Raise EPOCH to this attempt, never lowering it. Returns the EPOCH
        after the call; a value above this attempt means it is already stale."""
        import fcntl

        # Lock a stable inode, not EPOCH itself (atomic writes replace it).
        # The shared POSIX filesystem must support cross-host advisory locks.
        with open(self.root / "EPOCH.lock", "a+b") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            try:
                cur = self.epoch()
                if cur >= self.attempt:
                    return cur
                _atomic_write(self._epoch_path, f"{self.attempt}\n".encode())
                return self.attempt
            finally:
                fcntl.flock(lock, fcntl.LOCK_UN)

    # -- save ----------------------------------------------------------------

    def step_dir(self, step: int) -> Path:
        return self.attempt_dir / f"step-{step}"

    def save(self, step: int, state: Any) -> SaveResult:
        """Write this rank's shard of ``step`` and, on rank 0, the manifest and
        the publish record. ``state`` is bytes, a callable taking a binary file,
        or an object (``torch.save`` when torch is imported, else pickle).

        Rank 0 waits for every rank's ``.done`` (a torch.distributed barrier
        when a process group is initialised, else polling for
        ``barrier_timeout``) before writing the manifest. Each rank may save a
        step only once per attempt, even if that save fails: a durable exclusive
        reservation prevents retries from overwriting published contents."""
        ident = self._run.identity
        rank, world = ident.rank, ident.world_size
        self._run.heartbeat()
        try:
            return self._save(step, state, rank, world)
        finally:
            self._run.heartbeat()

    def _save(self, step: int, state: Any, rank: int, world: int) -> SaveResult:
        self._agree_incarnation(dist_if_initialized())
        d = self.step_dir(step)
        d.mkdir(parents=True, exist_ok=True)
        tracer = self._run._tracer
        inst = self._run._instruments
        start = time.perf_counter()
        attrs = self._run._span_attrs({A.ML_CHECKPOINT_STEP: step})
        if self._ledger_epoch is not None:
            attrs[A.ML_ATTEMPT_EPOCH] = self._ledger_epoch
        with tracer.start_as_current_span(A.SPAN_CHECKPOINT_SAVE, attributes=attrs) as span:
            # Reserve before touching any shard. Never remove the reservation:
            # even an interrupted save must not let a retry replace files that
            # rank 0 may already have included in a published manifest.
            rejected_rank = world
            try:
                if (self.published_dir / f"step-{step}.json").exists():
                    raise FileExistsError
                fd = os.open(d / f"shard-{rank}.reserved", os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
            except FileExistsError:
                rejected_rank = rank
            else:
                try:
                    os.fsync(fd)
                finally:
                    os.close(fd)
                _fsync_dir(d)
            dist = dist_if_initialized()
            if dist is not None:
                import torch

                # Every rank must accept its reservation before any rank can
                # exit or write a shard and enter the completion barrier.
                device = "cpu"
                if str(dist.get_backend()) == "nccl":  # pragma: no cover - needs GPUs
                    device = f"cuda:{torch.cuda.current_device()}"
                rejected = torch.tensor([rejected_rank], dtype=torch.int64, device=device)
                dist.all_reduce(rejected, op=dist.ReduceOp.MIN)
                rejected_rank = int(rejected.item())
            if rejected_rank != world:
                reason = f"checkpoint step {step} is already saved or reserved for rank {rejected_rank}"
                span.set_attribute(A.ML_CHECKPOINT_PUBLISHED, False)
                span.set_attribute(A.ML_CHECKPOINT_FENCED, True)
                span.set_attribute(A.ML_CHECKPOINT_FENCE, "none")
                span.set_status(Status(StatusCode.ERROR, reason))
                if self.on_stale == "raise":
                    raise StaleAttemptError(reason)
                _log.warning("%s", reason)
                return SaveResult(step, d, 0, False, True)
            buf = io.BytesIO()
            fmt = _serialize(state, buf)
            data = buf.getvalue()
            shard = d / f"shard-{rank}.pt"
            _atomic_write(shard, data)
            done = {"sha256": hashlib.sha256(data).hexdigest(), "bytes": len(data), "format": fmt}
            _atomic_write(d / f"shard-{rank}.done", json.dumps(done).encode())
            self._run.heartbeat()  # the shard is durable: the slow part of a save
            inst.ckpt_bytes.add(len(data), self._run._point_attrs({A.ML_CHECKPOINT_OP: "save"}))
            span.set_attribute(A.ML_CHECKPOINT_BYTES, len(data))

            if dist is not None:
                dist.barrier()  # every rank's .done exists past this point
            inst.ckpt_duration.record(
                time.perf_counter() - start, self._run._point_attrs({A.ML_CHECKPOINT_OP: "save"})
            )
            # outcome: (published, fenced, reason, total bytes, manifest
            # digest, fence, the ledger was required and unavailable)
            outcome = None
            if rank == 0:
                try:
                    outcome = self._finalize(step, d, world, poll=dist is None)
                except Exception as e:  # never leave the other ranks waiting
                    outcome = (False, False, f"checkpoint step {step}: {e}", None, None, None, False)
            if dist is not None:
                # Every rank learns the outcome, so all ranks resume from, or
                # raise on, the same thing.
                outcome = _broadcast_json(dist, outcome)
            if outcome is None:  # rank != 0 without a process group: unknown
                span.set_attribute(A.ML_CHECKPOINT_PUBLISHED, False)
                span.set_attribute(A.ML_CHECKPOINT_FENCED, False)
                return SaveResult(step, d, len(data), None)
            published, fenced, reason, total, mdigest, fence, unavailable = outcome
            span.set_attribute(A.ML_CHECKPOINT_PUBLISHED, published)
            span.set_attribute(A.ML_CHECKPOINT_FENCED, fenced)
            span.set_attribute(A.ML_CHECKPOINT_FENCE, fence or "none")
            if total is not None:
                span.set_attribute(A.ML_CHECKPOINT_BYTES, total)
            if mdigest:
                span.set_attribute(A.ML_CHECKPOINT_MANIFEST_DIGEST, mdigest)
            result = SaveResult(step, d, total or len(data), published, fenced, mdigest, fence)
            if published:
                if rank == 0:
                    inst.ckpt_step.set(step, self._run._point_attrs())
                return result
            span.set_status(Status(StatusCode.ERROR, reason))
            if unavailable:
                raise LedgerUnavailableError(reason)
            if not fenced:
                raise IncompleteCheckpointError(reason)
            if self.on_stale == "raise":
                raise StaleAttemptError(reason)
            _log.warning("%s", reason)
            return result

    def _finalize(self, step: int, d: Path, world: int, poll: bool):
        """Rank 0: wait for every .done, write the manifest, publish."""
        dones = self._wait_for_dones(d, world, poll=poll)
        if dones is None:
            msg = f"checkpoint step {step}: not every one of {world} shards became durable; not published"
            return (False, False, msg, None, None, None, False)
        manifest = {
            "attempt": self.attempt,
            "step": step,
            "world_size": world,
            "run_id": self._run.identity.run_id,
            "created_at": time.time(),
            "shards": [
                {"rank": r, "file": f"shard-{r}.pt", "sha256": dn["sha256"], "bytes": dn["bytes"],
                 "format": dn.get("format", "bytes")}
                for r, dn in sorted(dones.items())
            ],
        }
        mbytes = json.dumps(manifest, sort_keys=True, indent=1).encode()
        mpath = d / "manifest.json"
        _atomic_write(mpath, mbytes)  # last: every shard is durable
        mdigest = _digest(mbytes)
        total = sum(s["bytes"] for s in manifest["shards"])
        pstart = time.perf_counter()
        reason, fence, unavailable = self._publish(step, mpath, mdigest, total, world)
        self._run._instruments.ckpt_duration.record(
            time.perf_counter() - pstart, self._run._point_attrs({A.ML_CHECKPOINT_OP: "publish"})
        )
        published = reason is None
        return (published, not published and not unavailable, reason, total, mdigest, fence, unavailable)

    def _wait_for_dones(self, d: Path, world: int, poll: bool) -> Optional[Dict[int, Dict[str, Any]]]:
        deadline = time.monotonic() + (self.barrier_timeout if poll else 0)
        while True:
            dones: Dict[int, Dict[str, Any]] = {}
            for r in range(world):
                p = d / f"shard-{r}.done"
                try:
                    dones[r] = json.loads(p.read_text())
                except (FileNotFoundError, json.JSONDecodeError):
                    break
            if len(dones) == world:
                return dones
            if time.monotonic() >= deadline:
                return None
            time.sleep(self.poll_interval)

    def _publish(
        self, step: int, mpath: Path, mdigest: str, nbytes: int = 0, world: int = 1
    ) -> Tuple[Optional[str], Optional[str], bool]:
        """Publish. Returns (why it was not published or None, the fence that
        decided it, whether a required ledger was unavailable)."""
        epoch = self.epoch()
        if epoch != self.attempt:
            return (
                f"attempt {self.attempt} is stale (EPOCH is {epoch}): checkpoint step {step} "
                f"left unpublished at {mpath.parent}",
                "file",
                False,
            )
        rec = {
            "attempt": self.attempt,
            "step": step,
            "manifest": str(mpath.relative_to(self.root)) if mpath.is_relative_to(self.root) else str(mpath),
            "manifest_digest": mdigest,
        }
        if self._client is None:
            return self._publish_file(step, rec), "file", False
        if self._superseded:
            return f"{self._superseded}; checkpoint step {step} left unpublished at {mpath.parent}", "ledger", False
        if self._ledger_epoch is None:
            self._begin(_SHORT_BUDGET)
            if self._superseded:
                return f"{self._superseded}; checkpoint step {step} left unpublished at {mpath.parent}", "ledger", False
        if self._ledger_epoch is not None:
            ident = self._run.identity
            try:
                self._client.publish(
                    run_id=ident.run_id, phase_key=PHASE_KEY, step=step, attempt=self.attempt,
                    epoch=self._ledger_epoch, incarnation=self.incarnation or "", manifest_digest=mdigest,
                    uri=self._uri(mpath), nbytes=nbytes, world_size=world, fence=L.FENCE_LEDGER,
                )
            except L.LedgerRefused as e:
                return (
                    f"the ledger refused attempt {self.attempt}'s checkpoint step {step} ({e.reason}: {e}); "
                    f"left unpublished at {mpath.parent}",
                    "ledger",
                    False,
                )
            except L.LedgerUnreachable as e:
                self._degrade(str(e))
            else:
                self._write_record(step, rec, replace=True)
                self._report_pending()
                return None, "ledger", False
        if self._ledger.mode == "required":
            return (
                f"FORGE_ML_LEDGER=required and the ledger is unreachable: checkpoint step {step} "
                f"left unpublished at {mpath.parent}",
                None,
                True,
            )
        reason = self._publish_file(step, rec)
        if reason is None:
            self._claim(step, rec, mpath, nbytes, world)
        return reason, "file", False

    def _publish_file(self, step: int, rec: Dict[str, Any]) -> Optional[str]:
        """The file fence's publish: an exclusive create of the record."""
        if not self._write_record(step, rec, replace=False):
            target = self.published_dir / f"step-{step}.json"
            return f"checkpoint step {step} is already published ({target}); attempt {self.attempt}'s save left unpublished"
        return None

    def _write_record(self, step: int, rec: Dict[str, Any], replace: bool) -> bool:
        """Create ``published/step-<k>.json``; False when it exists. With
        ``replace`` (the ledger decided), a record of another manifest is
        replaced: the file is the ledger's cache. Under ``_records_lock``."""
        with self._records_lock():
            return self._write_record_locked(step, rec, replace)

    def _write_record_locked(self, step: int, rec: Dict[str, Any], replace: bool) -> bool:
        target = self.published_dir / f"step-{step}.json"
        try:
            fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
        except FileExistsError:
            if not replace:
                return False
            try:
                same = json.loads(target.read_text()).get("manifest_digest") == rec["manifest_digest"]
            except (OSError, ValueError):
                same = False
            if not same:
                _log.warning("replacing %s: the ledger published attempt %s's manifest for step %s",
                             target, self.attempt, step)
                _atomic_write(target, json.dumps(rec).encode())
            return True
        try:
            os.write(fd, json.dumps(rec).encode())
            os.fsync(fd)
        finally:
            os.close(fd)
        _fsync_dir(self.published_dir)
        return True

    def _claim(self, step: int, rec: Dict[str, Any], mpath: Path, nbytes: int, world: int) -> None:
        """Record a file-fenced publish for the ledger, reported at the next
        contact (``_report_pending``)."""
        pending = self.root / "pending"
        pending.mkdir(exist_ok=True)
        claim = {**rec, "uri": self._uri(mpath), "bytes": nbytes, "world_size": world,
                 "incarnation": self.incarnation or ""}
        _atomic_write(pending / f"step-{step}.json", json.dumps(claim).encode())

    # -- resume --------------------------------------------------------------

    def published(self) -> List[PublishedCheckpoint]:
        """Every published checkpoint, oldest step first, except those a
        rewind discarded (an earlier attempt's past ``FORGE_RESUME_FROM``'s
        step, under ``FORGE_RESUME_ATTEMPT``)."""
        out = []
        for p in self.published_dir.iterdir() if self.published_dir.exists() else []:
            if _STEP_FILE.match(p.name):
                try:
                    c = self._read_published(p)
                except (OSError, ValueError, KeyError, CheckpointError) as e:
                    _log.warning("skipping unreadable publish record %s: %s", p, e)
                    continue
                if not self._discarded(c.attempt, c.step):
                    out.append(c)
        return sorted(out, key=lambda c: c.step)

    def latest_published(self) -> Optional[PublishedCheckpoint]:
        """The newest published checkpoint, or the one ``FORGE_RESUME_FROM``
        names (a publish record or a manifest); None when there is none.
        With ``FORGE_RESUME_ATTEMPT`` (a remediation rewind sets both), the
        override applies to that attempt only: a later restart resumes from
        its newest checkpoint as usual, never from one the rewind discarded
        (an earlier attempt's past the override's step).

        With a ledger, resume is bound to this run's own storage (decision 8):
        the checkpoint the ledger handed this attempt competes with the records
        on disk, newest step first (a tie goes to the ledger's), and a
        candidate is used only when its manifest and every shard lie inside
        this checkpoint root, its manifest has the recorded digest, and every
        shard's sha256 matches the manifest. A candidate that fails is
        refused, logged, and the next newest is tried."""
        override = os.environ.get("FORGE_RESUME_FROM", "").strip()
        if override and not rewind_applies(self.attempt):
            override = ""  # a rewind's, for an earlier attempt: resume as usual
        if override:
            ckpt = self._read_published(Path(override))
            return self._verified(ckpt) if self.ledger_active else ckpt
        pubs = self.published()
        if not self.ledger_active:
            return pubs[-1] if pubs else None
        # (step, the ledger's first on a tie, source, loader)
        cands: List[Tuple[int, int, str, Callable[[], PublishedCheckpoint]]] = [
            (c.step, 0, str(c.manifest_path), lambda c=c: c) for c in pubs
        ]
        r = self._ledger_resume
        if r is not None and not self._discarded(r.attempt, r.step):
            cands.append((r.step, 1, r.uri, lambda r=r: self._ledger_manifest(r)))
        for step, _, source, get in sorted(cands, key=lambda c: (c[0], c[1]), reverse=True):
            try:
                return self._verified(get())
            except (OSError, ValueError, KeyError, CheckpointError) as e:
                if (step, source) not in self._refused_logged:  # once per candidate
                    self._refused_logged.add((step, source))
                    _log.warning("reliant_forge.train: not resuming from checkpoint step %s (%s): %s",
                                 step, source, e)
        return None

    def _inside_root(self, path: Path) -> bool:
        return Path(os.path.realpath(path)).is_relative_to(Path(os.path.realpath(self.root)))

    def _ledger_manifest(self, r: L.ResumePoint) -> PublishedCheckpoint:
        """The ledger's resume point as a manifest: a ``file:`` URI, read with
        the digest the ledger recorded."""
        parsed = urllib.parse.urlparse(r.uri)
        if parsed.scheme != "file" or parsed.netloc not in ("", "localhost"):
            raise CheckpointError("the ledger's checkpoint is not a file in this checkpoint root")
        if not r.manifest_digest:
            raise CheckpointError("the ledger recorded no manifest digest")
        return self._read_manifest(Path(urllib.parse.unquote(parsed.path)), r.manifest_digest)

    def _verified(self, ckpt: PublishedCheckpoint) -> PublishedCheckpoint:
        """``ckpt`` when it lies inside this checkpoint root and every shard's
        sha256 matches its manifest, else CheckpointError. A manifest already
        verified at this digest is not read again."""
        key = (str(ckpt.manifest_path), ckpt.manifest_digest)
        if key in self._verified_manifests:
            return ckpt
        if key in self._refused_manifests:
            raise CheckpointError(self._refused_manifests[key])
        try:
            self._verify(ckpt)
        except (OSError, ValueError, KeyError, CheckpointError) as e:
            self._refused_manifests[key] = str(e)
            raise
        self._verified_manifests.add(key)
        return ckpt

    def _verify(self, ckpt: PublishedCheckpoint) -> None:
        root = os.path.realpath(self.root)
        if not self._inside_root(ckpt.manifest_path):
            raise CheckpointError(f"its manifest lies outside this checkpoint root ({root})")
        shards = ckpt.manifest.get("shards")
        if not isinstance(shards, list) or not shards:
            raise CheckpointError("its manifest lists no shards")
        for entry in shards:
            path = ckpt.directory / str(entry["file"])
            if not self._inside_root(path):
                raise CheckpointError(f"shard {entry['file']} lies outside this checkpoint root ({root})")
            h = hashlib.sha256()
            with open(path, "rb") as f:
                for chunk in iter(lambda: f.read(1 << 20), b""):
                    h.update(chunk)
            if h.hexdigest() != entry["sha256"]:
                raise CheckpointError(f"shard {entry['file']} does not match its sha256 in the manifest")

    def _read_published(self, path: Path) -> PublishedCheckpoint:
        rec = json.loads(path.read_text())
        if "manifest" in rec:
            mpath = Path(rec["manifest"])
            if not mpath.is_absolute():
                mpath = self.root / mpath
            want = rec.get("manifest_digest")
        else:  # a manifest itself
            mpath, want = path, None
        return self._read_manifest(mpath, want)

    def _read_manifest(self, mpath: Path, want: Optional[str]) -> PublishedCheckpoint:
        mbytes = mpath.read_bytes()
        digest = _digest(mbytes)
        if want and want != digest:
            raise CheckpointError(f"manifest {mpath} digest {digest} != published {want}")
        manifest = json.loads(mbytes)
        return PublishedCheckpoint(int(manifest["step"]), int(manifest["attempt"]), mpath, digest, manifest)

    def _agreed_latest(self) -> Optional[PublishedCheckpoint]:
        """latest_published, and with a ledger and a process group, rank 0's
        choice on every rank (only rank 0 holds the ledger's answer).
        Collective then: every rank calls load(), as every rank calls save()."""
        dist = dist_if_initialized()
        if not self.ledger_active or dist is None or dist.get_world_size() == 1:
            return self.latest_published()
        mine = self.latest_published() if dist.get_rank() == 0 else None
        pick = _broadcast_json(dist, [str(mine.manifest_path), mine.manifest_digest] if mine else None)
        if pick is None:
            return None
        return mine if mine is not None else self._read_manifest(Path(pick[0]), pick[1])

    def load(
        self,
        checkpoint: Optional[PublishedCheckpoint] = None,
        rank: Optional[int] = None,
        **torch_load_kwargs: Any,
    ) -> Any:
        """Load this rank's shard of ``checkpoint`` (the newest published one
        by default), verifying its digest. Returns None when nothing is
        published. Bytes and custom shards come back as bytes."""
        ckpt = checkpoint or self._agreed_latest()
        if ckpt is None:
            return None
        if self.ledger_active:
            # Explicit checkpoints must obey the same contract as selection:
            # trust the digest-checked manifest on disk, not caller-supplied fields.
            ckpt = self._verified(self._read_manifest(ckpt.manifest_path, ckpt.manifest_digest))
        rank = self._run.identity.rank if rank is None else rank
        self._run.heartbeat()
        start = time.perf_counter()
        attrs = self._run._span_attrs(
            {A.ML_CHECKPOINT_STEP: ckpt.step, A.ML_CHECKPOINT_ATTEMPT: ckpt.attempt}
        )
        with self._run._tracer.start_as_current_span(A.SPAN_CHECKPOINT_LOAD, attributes=attrs) as span:
            entry = next((s for s in ckpt.manifest["shards"] if s["rank"] == rank), None)
            if entry is None:
                raise CheckpointError(f"checkpoint step {ckpt.step} has no shard for rank {rank}")
            data = (ckpt.directory / entry["file"]).read_bytes()
            if hashlib.sha256(data).hexdigest() != entry["sha256"]:
                raise CheckpointError(f"shard {entry['file']} of step {ckpt.step} does not match its digest")
            span.set_attribute(A.ML_CHECKPOINT_BYTES, len(data))
            state = _deserialize(entry.get("format", "bytes"), data, **torch_load_kwargs)
        pa = self._run._point_attrs({A.ML_CHECKPOINT_OP: "load"})
        self._run._instruments.ckpt_duration.record(time.perf_counter() - start, pa)
        self._run._instruments.ckpt_bytes.add(len(data), pa)
        self._run.heartbeat()
        return state


def rewind_applies(attempt: int, env: Optional[Mapping[str, str]] = None) -> bool:
    """Whether a rewind's environment (``FORGE_RESUME_FROM``,
    ``FORGE_SKIP_DATA``) applies to ``attempt``: always without
    ``FORGE_RESUME_ATTEMPT``, else only to the attempt it names. ML
    remediation's rewind writes them in a ConfigMap the run's pods load, so
    they outlive the attempt they were meant for."""
    env = os.environ if env is None else env
    raw = env.get("FORGE_RESUME_ATTEMPT", "").strip()
    if not raw:
        return True
    try:
        return int(raw) == attempt
    except ValueError:
        raise ValueError(f"FORGE_RESUME_ATTEMPT={raw!r} is not an integer") from None


def skip_data_range(attempt: int, env: Optional[Mapping[str, str]] = None) -> Optional[Tuple[int, int]]:
    """``FORGE_SKIP_DATA`` ("<from>:<to>") as ``(from, to)``: the data of
    steps from+1 through to is skipped. None when unset or meant for another
    attempt."""
    env = os.environ if env is None else env
    raw = env.get("FORGE_SKIP_DATA", "").strip()
    if not raw or not rewind_applies(attempt, env):
        return None
    lo, sep, hi = raw.partition(":")
    try:
        a, b = int(lo), int(hi)
    except ValueError:
        a = b = -1
    if not sep or a < 0 or b <= a:
        raise ValueError(f"FORGE_SKIP_DATA={raw!r} is not <from>:<to> with 0 <= from < to")
    return a, b
