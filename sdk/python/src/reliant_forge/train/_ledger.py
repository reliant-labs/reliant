"""The training-run ledger's client: three Connect calls over the standard
library (forge docs/proposals/ml-training-ledger.md, decisions 2 and 3).

This is the one transport the SDK owns (reliant-for-ml decision 26, amended
2026-12-09): an atomic checkpoint fence needs a synchronous answer, which
OpenTelemetry export cannot give. It is active only when a ledger is
configured, and it never blocks training past ``FORGE_ML_LEDGER_TIMEOUT``.

Configuration (all optional; with no URL or no token file the SDK behaves
exactly as it did before the ledger)::

    FORGE_ML_LEDGER             auto (default) | required | off
    FORGE_ML_LEDGER_URL         the control plane's base URL
    FORGE_ML_LEDGER_TOKEN_FILE  a file holding an ml:ledger access token,
                                re-read on every call (a renewal needs no
                                restart)
    FORGE_ML_LEDGER_TIMEOUT     seconds to retry a call before degrading
                                (default 30)

THE WIRE CONTRACT. Connect's unary JSON protocol (POST
``<url>/controlplane.v1.MlTrainingLedgerService/<Method>``, protojson field
names, int64 as decimal strings), bearer-authenticated. The control plane's
``proto/services/ml_training_ledger/v1`` implements exactly these messages:

    BeginMlAttempt
      req  runId phaseKey attempt incarnation worldSize holder project
           resumeFromStep? checkpointRoot
      resp epoch  resume?{step attempt uri manifestDigest fence}
    PublishMlCheckpoint
      req  runId phaseKey step attempt epoch? incarnation manifestDigest
           tier uri bytes worldSize fence (ML_CHECKPOINT_FENCE_LEDGER|_FILE)
      resp status (ML_CHECKPOINT_STATUS_DURABLE | _ORPHANED)
    EndMlAttempt
      req  runId phaseKey attempt epoch? incarnation exitKind exitDetail
           endStep?
      resp {}

CHECKPOINT ROOTS (decision 8, option c: resume is bound to storage).
``checkpointRoot`` is the ``file:`` URI of the root the incarnation writes
under (``FORGE_CHECKPOINT_ROOT``). The ledger records it with the
incarnation's epoch row, and refuses a ``PublishMlCheckpoint`` (either fence)
whose ``uri`` does not lie inside the root its incarnation declared at Begin:
same scheme and authority, and after normalising (``.`` and ``..``
segments resolved, percent-decoded) a path equal to the root's or beneath it
at a ``/`` boundary. The refusal is InvalidArgument, reason
``checkpoint_uri_outside_root``. A file-fenced claim (no epoch) whose
incarnation never began is checked against the root of the run's newest
Begin. The SDK binds resume to storage independently: it uses a checkpoint
only inside its own root with matching manifest and shard digests.

A refusal carries its reason in the ``x-forge-error-reason`` header:
FailedPrecondition ``attempt_superseded``, ``attempt_fenced`` or
``checkpoint_step_published``, or InvalidArgument
``checkpoint_uri_outside_root``. Every other failure (the network, a 5xx,
Unavailable, Unimplemented from an older control plane, ResourceExhausted,
an unentitled org, a revoked token) is "unreachable": the caller degrades to
the file fence (decision 3) and never fails training over it.
"""

from __future__ import annotations

import json
import logging
import os
import random
import time
import urllib.error
import urllib.request
from dataclasses import dataclass
from typing import Any, Callable, Dict, Optional

_log = logging.getLogger("reliant_forge.train")

SERVICE = "controlplane.v1.MlTrainingLedgerService"
REASON_HEADER = "x-forge-error-reason"

#: The refusals: the ledger answered, and the answer is no.
REASON_SUPERSEDED = "attempt_superseded"
REASON_FENCED = "attempt_fenced"
REASON_STEP_PUBLISHED = "checkpoint_step_published"
REASON_URI_OUTSIDE_ROOT = "checkpoint_uri_outside_root"

FENCE_LEDGER = "ML_CHECKPOINT_FENCE_LEDGER"
FENCE_FILE = "ML_CHECKPOINT_FENCE_FILE"
STATUS_ORPHANED = "ML_CHECKPOINT_STATUS_ORPHANED"

MODES = ("auto", "required", "off")
DEFAULT_TIMEOUT = 30.0

# Connect codes worth retrying within the budget; any other failure degrades
# at once (retrying Unimplemented or Unauthenticated changes nothing).
_TRANSIENT = frozenset({"unavailable", "deadline_exceeded", "resource_exhausted", "aborted", "internal", "unknown"})
# Connect's HTTP-status mapping for an error body that names no code.
_HTTP_CODE = {400: "invalid_argument", 401: "unauthenticated", 403: "permission_denied", 404: "unimplemented",
              408: "deadline_exceeded", 409: "aborted", 412: "failed_precondition", 429: "resource_exhausted",
              501: "unimplemented", 502: "unavailable", 503: "unavailable", 504: "deadline_exceeded"}


class LedgerRefused(Exception):
    """The ledger answered and refused: a stale attempt, or a step already
    published. Not an outage: the caller fences."""

    def __init__(self, reason: str, message: str) -> None:
        super().__init__(message)
        self.reason = reason


class LedgerUnreachable(Exception):
    """The ledger could not decide (the network, an outage, an older control
    plane, a refused credential). The caller degrades to the file fence."""

    def __init__(self, code: str, message: str) -> None:
        super().__init__(f"{code}: {message}")
        self.code = code


@dataclass(frozen=True)
class Config:
    mode: str
    url: str
    token_file: str
    timeout: float

    @property
    def configured(self) -> bool:
        """A ledger is in use: a URL and a token file, and not ``off``."""
        return self.mode != "off" and bool(self.url) and bool(self.token_file)


def config_from_env(mode: Optional[str] = None, env: Optional[Dict[str, str]] = None) -> Config:
    env = os.environ if env is None else env
    mode = (mode or env.get("FORGE_ML_LEDGER", "") or "auto").strip().lower()
    if mode not in MODES:
        raise ValueError(f"FORGE_ML_LEDGER / ledger= must be one of {MODES}, got {mode!r}")
    raw = env.get("FORGE_ML_LEDGER_TIMEOUT", "").strip()
    try:
        timeout = float(raw) if raw else DEFAULT_TIMEOUT
    except ValueError:
        raise ValueError(f"FORGE_ML_LEDGER_TIMEOUT={raw!r} is not a number of seconds") from None
    return Config(
        mode=mode,
        url=env.get("FORGE_ML_LEDGER_URL", "").strip().rstrip("/"),
        token_file=env.get("FORGE_ML_LEDGER_TOKEN_FILE", "").strip(),
        timeout=max(0.0, timeout),
    )


@dataclass(frozen=True)
class ResumePoint:
    """The published checkpoint the ledger handed an attempt to resume from."""

    step: int
    attempt: int
    uri: str
    manifest_digest: str
    fence: str


@dataclass(frozen=True)
class Begun:
    epoch: int
    resume: Optional[ResumePoint]


class Client:
    """The three ledger calls. Every call retries transient failures with
    jittered backoff until ``budget`` seconds have passed, then raises
    LedgerUnreachable; a refusal raises LedgerRefused at once."""

    def __init__(self, cfg: Config, *, sleep: Callable[[float], None] = time.sleep) -> None:
        self.cfg = cfg
        self._sleep = sleep

    # -- the calls -----------------------------------------------------------

    def begin(self, *, run_id: str, phase_key: str, attempt: int, incarnation: str, world_size: int,
              holder: str, project: str, checkpoint_root: str, resume_from_step: Optional[int] = None,
              budget: Optional[float] = None) -> Begun:
        body: Dict[str, Any] = {
            "runId": run_id, "phaseKey": phase_key, "attempt": attempt, "incarnation": incarnation,
            "worldSize": world_size, "holder": holder, "project": project, "checkpointRoot": checkpoint_root,
        }
        if resume_from_step is not None:
            body["resumeFromStep"] = str(resume_from_step)
        out = self._call("BeginMlAttempt", body, budget)
        r = out.get("resume")
        resume = None
        if r and r.get("uri"):
            resume = ResumePoint(step=int(r.get("step", 0)), attempt=int(r.get("attempt", 0)), uri=str(r["uri"]),
                                 manifest_digest=str(r.get("manifestDigest", "")), fence=str(r.get("fence", "")))
        return Begun(epoch=int(out.get("epoch", 0)), resume=resume)

    def publish(self, *, run_id: str, phase_key: str, step: int, attempt: int, epoch: Optional[int],
                incarnation: str, manifest_digest: str, uri: str, nbytes: int, world_size: int,
                fence: str, tier: str = "shared_fs", budget: Optional[float] = None) -> str:
        """Returns the recorded status (``…_DURABLE`` or, for a late file
        claim of a superseded attempt, ``…_ORPHANED``)."""
        body: Dict[str, Any] = {
            "runId": run_id, "phaseKey": phase_key, "step": str(step), "attempt": attempt,
            "incarnation": incarnation, "manifestDigest": manifest_digest, "tier": tier, "uri": uri,
            "bytes": str(nbytes), "worldSize": world_size, "fence": fence,
        }
        if epoch is not None:
            body["epoch"] = str(epoch)
        return str(self._call("PublishMlCheckpoint", body, budget).get("status", ""))

    def end(self, *, run_id: str, phase_key: str, attempt: int, epoch: Optional[int], incarnation: str,
            exit_kind: str, exit_detail: str = "", end_step: Optional[int] = None,
            budget: Optional[float] = None) -> None:
        body: Dict[str, Any] = {
            "runId": run_id, "phaseKey": phase_key, "attempt": attempt, "incarnation": incarnation,
            "exitKind": exit_kind, "exitDetail": exit_detail[:1024],
        }
        if epoch is not None:
            body["epoch"] = str(epoch)
        if end_step is not None:
            body["endStep"] = str(end_step)
        self._call("EndMlAttempt", body, budget)

    # -- transport -----------------------------------------------------------

    def _call(self, method: str, body: Dict[str, Any], budget: Optional[float]) -> Dict[str, Any]:
        budget = self.cfg.timeout if budget is None else budget
        deadline = time.monotonic() + budget
        delay = 0.25
        while True:
            try:
                return self._once(method, body, max(1.0, deadline - time.monotonic()))
            except LedgerUnreachable as e:
                left = deadline - time.monotonic()
                if e.code not in _TRANSIENT or left <= 0:
                    raise
                self._sleep(min(left, delay * (0.5 + random.random())))
                delay = min(delay * 2, 5.0)

    def _once(self, method: str, body: Dict[str, Any], timeout: float) -> Dict[str, Any]:
        try:
            with open(self.cfg.token_file, encoding="utf-8") as f:
                token = f.read().strip()
        except OSError as e:
            raise LedgerUnreachable("unauthenticated", f"cannot read the ledger token file: {e.strerror}") from None
        if not token:
            raise LedgerUnreachable("unauthenticated", "the ledger token file is empty (not delivered yet?)")
        req = urllib.request.Request(
            f"{self.cfg.url}/{SERVICE}/{method}",
            data=json.dumps(body).encode(),
            method="POST",
            headers={
                "Content-Type": "application/json",
                "Connect-Protocol-Version": "1",
                "Authorization": f"Bearer {token}",
            },
        )
        try:
            with urllib.request.urlopen(req, timeout=timeout) as resp:  # noqa: S310 - a declared https URL
                raw = resp.read()
        except urllib.error.HTTPError as e:
            raise _error(e) from None
        except (urllib.error.URLError, OSError, TimeoutError) as e:
            reason = getattr(e, "reason", e)
            raise LedgerUnreachable("unavailable", str(reason)) from None
        try:
            out = json.loads(raw or b"{}")
        except ValueError:
            raise LedgerUnreachable("unknown", "the ledger answered with something that is not JSON") from None
        return out if isinstance(out, dict) else {}


def _error(e: "urllib.error.HTTPError") -> Exception:
    try:
        payload = json.loads(e.read() or b"{}")
    except (ValueError, OSError):
        payload = {}
    code = str(payload.get("code") or _HTTP_CODE.get(e.code, "unavailable" if e.code >= 500 else "unknown"))
    message = str(payload.get("message") or e.reason or "")
    reason = (e.headers.get(REASON_HEADER) if e.headers else None) or ""
    if code == "failed_precondition" and reason in (REASON_SUPERSEDED, REASON_FENCED, REASON_STEP_PUBLISHED):
        return LedgerRefused(reason, message)
    if code == "invalid_argument" and reason == REASON_URI_OUTSIDE_ROOT:
        return LedgerRefused(reason, message)
    return LedgerUnreachable(code, message)
