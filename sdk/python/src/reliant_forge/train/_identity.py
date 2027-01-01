"""Run, attempt and rank identity from the environment a training template
sets (forge's slice-T contract §2)."""

from __future__ import annotations

import os
import sys
import uuid
import warnings
from dataclasses import dataclass
from typing import Mapping, Optional


@dataclass(frozen=True)
class Identity:
    """Who this process is: the run, the attempt (1-based), and its rank."""

    run_id: str
    attempt: int
    world_size: int
    rank: int
    local_rank: int
    #: False when the run id was generated: such a run cannot be joined to
    #: its JobSet.
    tracked: bool = True


def _int(env: Mapping[str, str], name: str) -> Optional[int]:
    raw = env.get(name, "").strip()
    if not raw:
        return None
    try:
        return int(raw)
    except ValueError:
        raise ValueError(f"{name}={raw!r} is not an integer") from None


def dist_if_initialized():
    """torch.distributed when torch is already imported and a process group is
    initialised, else None. Never imports torch itself."""
    if "torch" not in sys.modules:
        return None
    try:
        import torch.distributed as dist
    except ImportError:  # pragma: no cover
        return None
    if dist.is_available() and dist.is_initialized():
        return dist
    return None


def resolve(
    run_id: Optional[str] = None,
    attempt: Optional[int] = None,
    world_size: Optional[int] = None,
    rank: Optional[int] = None,
    env: Optional[Mapping[str, str]] = None,
) -> Identity:
    """Resolve identity. Explicit arguments win; then:

    - attempt: ``FORGE_ATTEMPT`` (1-based), else ``FORGE_RESTART_ATTEMPT`` + 1
      (JobSet's 0-based restart attempt), else 1;
    - run id: ``FORGE_RUN`` (the JobSet uid), else a generated id with a warning;
    - rank / world size: torch.distributed when initialised, else ``RANK`` /
      ``WORLD_SIZE`` / ``LOCAL_RANK``, else a single process.
    """
    env = os.environ if env is None else env
    tracked = True
    if run_id is None:
        run_id = env.get("FORGE_RUN", "").strip() or None
    if run_id is None:
        run_id = uuid.uuid4().hex
        tracked = False
        warnings.warn(
            "reliant_forge.train: FORGE_RUN is not set, so this run got a generated id "
            f"({run_id}) and cannot be joined to its JobSet; pass run_id= or set FORGE_RUN",
            stacklevel=3,
        )
    if attempt is None:
        attempt = _int(env, "FORGE_ATTEMPT")
    if attempt is None:
        restart = _int(env, "FORGE_RESTART_ATTEMPT")
        attempt = restart + 1 if restart is not None else 1
    if attempt < 1:
        raise ValueError(f"attempt must be >= 1, got {attempt}")
    dist = dist_if_initialized()
    if rank is None:
        rank = dist.get_rank() if dist else _int(env, "RANK")
    if world_size is None:
        world_size = dist.get_world_size() if dist else _int(env, "WORLD_SIZE")
    local_rank = _int(env, "LOCAL_RANK")
    rank = 0 if rank is None else rank
    world_size = 1 if world_size is None else world_size
    if not 0 <= rank < world_size:
        raise ValueError(f"rank {rank} is outside world size {world_size}")
    return Identity(
        run_id=run_id,
        attempt=attempt,
        world_size=world_size,
        rank=rank,
        local_rank=rank if local_rank is None else local_rank,
        tracked=tracked,
    )
