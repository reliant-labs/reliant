"""Fenced, sharded checkpoints on a shared POSIX filesystem (slice-T contract §4).

Layout under the root (``FORGE_CHECKPOINT_ROOT``)::

    EPOCH                               highest attempt that has started; only increases
    EPOCH.lock                          stable cross-host advisory-lock inode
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
the fence is best-effort across hosts; the durable fence is the control-plane
ledger, which arrives with its table.
"""

from __future__ import annotations

import hashlib
import io
import json
import logging
import os
import pickle
import re
import sys
import time
import uuid
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional, Union

from opentelemetry.trace import Status, StatusCode

from . import _attrs as A
from ._identity import dist_if_initialized

_log = logging.getLogger("reliant_forge.train")

_STEP_FILE = re.compile(r"^step-(\d+)\.json$")


class CheckpointError(Exception):
    """A checkpoint could not be saved or loaded."""


class StaleAttemptError(CheckpointError):
    """A newer attempt has started (EPOCH moved past this one), so this
    attempt's checkpoint was not published."""


class IncompleteCheckpointError(CheckpointError):
    """Not every rank's shard became durable in time, so the checkpoint was
    not published."""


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
    ) -> None:
        if on_stale not in ("raise", "log"):
            raise ValueError("on_stale must be 'raise' or 'log'")
        self.root = Path(root)
        self._run = run
        self.attempt = run.identity.attempt
        self.attempt_dir = Path(attempt_dir) if attempt_dir else self.root / f"attempt-{self.attempt}"
        self.published_dir = self.root / "published"
        self.on_stale = on_stale
        self.barrier_timeout = barrier_timeout
        self.poll_interval = poll_interval
        self.root.mkdir(parents=True, exist_ok=True)
        self.published_dir.mkdir(exist_ok=True)
        self.attempt_dir.mkdir(parents=True, exist_ok=True)
        self.raise_epoch()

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
        d = self.step_dir(step)
        d.mkdir(parents=True, exist_ok=True)
        tracer = self._run._tracer
        inst = self._run._instruments
        start = time.perf_counter()
        attrs = self._run._span_attrs({A.ML_CHECKPOINT_STEP: step})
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
            inst.ckpt_bytes.add(len(data), self._run._point_attrs({A.ML_CHECKPOINT_OP: "save"}))
            span.set_attribute(A.ML_CHECKPOINT_BYTES, len(data))

            if dist is not None:
                dist.barrier()  # every rank's .done exists past this point
            inst.ckpt_duration.record(
                time.perf_counter() - start, self._run._point_attrs({A.ML_CHECKPOINT_OP: "save"})
            )
            # outcome: (published, fenced, reason, total bytes, manifest digest)
            outcome = None
            if rank == 0:
                try:
                    outcome = self._finalize(step, d, world, poll=dist is None)
                except Exception as e:  # never leave the other ranks waiting
                    outcome = (False, False, f"checkpoint step {step}: {e}", None, None)
            if dist is not None:
                # Every rank learns the outcome, so all ranks resume from, or
                # raise on, the same thing.
                outcome = _broadcast_json(dist, outcome)
            if outcome is None:  # rank != 0 without a process group: unknown
                span.set_attribute(A.ML_CHECKPOINT_PUBLISHED, False)
                span.set_attribute(A.ML_CHECKPOINT_FENCED, False)
                return SaveResult(step, d, len(data), None)
            published, fenced, reason, total, mdigest = outcome
            span.set_attribute(A.ML_CHECKPOINT_PUBLISHED, published)
            span.set_attribute(A.ML_CHECKPOINT_FENCED, fenced)
            if total is not None:
                span.set_attribute(A.ML_CHECKPOINT_BYTES, total)
            if mdigest:
                span.set_attribute(A.ML_CHECKPOINT_MANIFEST_DIGEST, mdigest)
            result = SaveResult(step, d, total or len(data), published, fenced, mdigest)
            if published:
                if rank == 0:
                    inst.ckpt_step.set(step, self._run._point_attrs())
                return result
            span.set_status(Status(StatusCode.ERROR, reason))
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
            return (False, False, msg, None, None)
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
        reason = self._publish(step, mpath, mdigest)
        self._run._instruments.ckpt_duration.record(
            time.perf_counter() - pstart, self._run._point_attrs({A.ML_CHECKPOINT_OP: "publish"})
        )
        return (reason is None, reason is not None, reason, total, mdigest)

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

    def _publish(self, step: int, mpath: Path, mdigest: str) -> Optional[str]:
        """Publish; return None on success, else why the save was fenced."""
        epoch = self.epoch()
        if epoch != self.attempt:
            return (
                f"attempt {self.attempt} is stale (EPOCH is {epoch}): checkpoint step {step} "
                f"left unpublished at {mpath.parent}"
            )
        rec = {
            "attempt": self.attempt,
            "step": step,
            "manifest": str(mpath.relative_to(self.root)) if mpath.is_relative_to(self.root) else str(mpath),
            "manifest_digest": mdigest,
        }
        target = self.published_dir / f"step-{step}.json"
        try:
            fd = os.open(target, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o644)
        except FileExistsError:
            return f"checkpoint step {step} is already published ({target}); attempt {self.attempt}'s save left unpublished"
        try:
            os.write(fd, json.dumps(rec).encode())
            os.fsync(fd)
        finally:
            os.close(fd)
        _fsync_dir(self.published_dir)
        return None

    # -- resume --------------------------------------------------------------

    def published(self) -> List[PublishedCheckpoint]:
        """Every published checkpoint, oldest step first."""
        out = []
        for p in self.published_dir.iterdir() if self.published_dir.exists() else []:
            if _STEP_FILE.match(p.name):
                try:
                    out.append(self._read_published(p))
                except (OSError, ValueError, KeyError) as e:
                    _log.warning("skipping unreadable publish record %s: %s", p, e)
        return sorted(out, key=lambda c: c.step)

    def latest_published(self) -> Optional[PublishedCheckpoint]:
        """The newest published checkpoint, or the one ``FORGE_RESUME_FROM``
        names (a publish record or a manifest); None when there is none."""
        override = os.environ.get("FORGE_RESUME_FROM", "").strip()
        if override:
            return self._read_published(Path(override))
        pubs = self.published()
        return pubs[-1] if pubs else None

    def _read_published(self, path: Path) -> PublishedCheckpoint:
        rec = json.loads(path.read_text())
        if "manifest" in rec:
            mpath = Path(rec["manifest"])
            if not mpath.is_absolute():
                mpath = self.root / mpath
            want = rec.get("manifest_digest")
        else:  # a manifest itself
            mpath, want = path, None
        mbytes = mpath.read_bytes()
        digest = _digest(mbytes)
        if want and want != digest:
            raise CheckpointError(f"manifest {mpath} digest {digest} != published {want}")
        manifest = json.loads(mbytes)
        return PublishedCheckpoint(int(manifest["step"]), int(manifest["attempt"]), mpath, digest, manifest)

    def load(
        self,
        checkpoint: Optional[PublishedCheckpoint] = None,
        rank: Optional[int] = None,
        **torch_load_kwargs: Any,
    ) -> Any:
        """Load this rank's shard of ``checkpoint`` (the newest published one
        by default), verifying its digest. Returns None when nothing is
        published. Bytes and custom shards come back as bytes."""
        ckpt = checkpoint or self.latest_published()
        if ckpt is None:
            return None
        rank = self._run.identity.rank if rank is None else rank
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
        return state
