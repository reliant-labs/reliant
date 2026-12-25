"""Dump requests: the remediation executor asks a rank to dump, the rank
dumps itself.

forge's ML remediation executor carries out a ``dump`` action (a ``hang`` or
``straggler`` rule, forge docs/proposals/ml-remediation.md §2.5) by
recording it, never by entering the pod: it holds no ``pods/exec``, and
PyTorch's on-demand trigger (``TORCH_NCCL_DEBUG_INFO_PIPE_FILE``) is a named
pipe inside the rank's container. Each request is a Kubernetes Event on each
of the run's pods::

    involvedObject  the Pod (kind Pod, its name and namespace)
    reason          ForgeRemediation
    action          dump
    annotations     forge.dev/remediation-dump-request: <the action id>

This module is the other half: a daemon thread of the training process that
polls its own pod's Events and, for each request it has not handled, dumps
from inside the process, where every mechanism is reachable:

* the Python stacks of every thread (``faulthandler``), always;
* PyTorch's NCCL flight recorder, when torch is loaded with NCCL: through the
  debug pipe when ``TORCH_NCCL_DEBUG_INFO_PIPE_FILE`` is set (PyTorch then
  writes its own dump to ``TORCH_NCCL_DEBUG_INFO_TEMP_FILE<rank>``, as it
  documents), else ``torch._C._distributed_c10d._dump_nccl_trace()`` written
  to the dump directory. Neither exists on CPU (gloo) runs, and the stacks
  stand alone there.

The files go to ``<dir>/<action id>/rank-<rank>.*``, and the dump is recorded
as one ``ml.attempt.dump`` log record naming the request and the files.

THE WATCH NEVER STOPS TRAINING. It reads the API server with the pod's own
ServiceAccount token over the standard library (no Kubernetes client), and
every failure is logged once and retried at the next poll; a 401 or 403 (the
pod's ServiceAccount may not list Events in its namespace) stops the watch
with one warning naming the grant. Its Role is one rule:
``events: list`` in the training namespace.

Configuration (all optional)::

    FORGE_ML_DUMP_REQUESTS  auto (default: on inside a pod) | off
    FORGE_ML_DUMP_DIR       where dumps go (default: <FORGE_CHECKPOINT_ROOT>/dumps
                            when that is a local path, else <tmp>/forge-dumps)
    FORGE_ML_DUMP_POLL      seconds between polls (default 15)
    POD_NAME, POD_NAMESPACE the pod (default: HOSTNAME and the
                            ServiceAccount's namespace file)

A request recorded before this process started is not dumped: it was meant
for an earlier container of the pod.
"""

from __future__ import annotations

import datetime as _dt
import faulthandler
import json
import logging
import os
import ssl
import sys
import tempfile
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, List, Optional

_log = logging.getLogger("reliant_forge.train")

#: The executor's Event (forge internal/mlremediator): reason, action and the
#: annotation naming the request. A public contract: never renamed.
EVENT_REASON = "ForgeRemediation"
EVENT_ACTION = "dump"
ANNOTATION_DUMP_REQUEST = "forge.dev/remediation-dump-request"

#: The log record a dump emits.
EVENT_DUMP = "ml.attempt.dump"
ATTR_DUMP_REQUEST = "ml.attempt.dump.request"
ATTR_DUMP_FILES = "ml.attempt.dump.files"

MODES = ("auto", "off")
DEFAULT_POLL = 15.0

_SA_DIR = "/var/run/secrets/kubernetes.io/serviceaccount"


@dataclass
class Config:
    """Where the watch reads from and dumps to."""

    api: str
    namespace: str
    pod: str
    token_file: str
    ca_file: Optional[str]
    dump_dir: str
    poll: float = DEFAULT_POLL


def config_from_env(
    mode: Optional[str] = None,
    checkpoint_root: Optional[str] = None,
    env: Optional[Dict[str, str]] = None,
) -> Optional[Config]:
    """The watch's configuration inside a Kubernetes pod, or None: ``off``,
    or not in a pod (no API server address or no ServiceAccount token)."""
    env = dict(os.environ) if env is None else env
    mode = (mode or env.get("FORGE_ML_DUMP_REQUESTS") or "auto").strip().lower()
    if mode not in MODES:
        raise ValueError(f"FORGE_ML_DUMP_REQUESTS={mode!r}: one of {', '.join(MODES)}")
    if mode == "off":
        return None
    host, port = env.get("KUBERNETES_SERVICE_HOST", ""), env.get("KUBERNETES_SERVICE_PORT", "443")
    token = os.path.join(_SA_DIR, "token")
    if not host or not os.path.exists(token):
        return None
    namespace = env.get("POD_NAMESPACE", "").strip()
    if not namespace:
        try:
            with open(os.path.join(_SA_DIR, "namespace"), encoding="utf-8") as f:
                namespace = f.read().strip()
        except OSError:
            return None
    pod = env.get("POD_NAME", "").strip() or env.get("HOSTNAME", "").strip()
    if not pod:
        return None
    if ":" in host and not host.startswith("["):
        host = f"[{host}]"  # an IPv6 service address
    ca = os.path.join(_SA_DIR, "ca.crt")
    return Config(
        api=f"https://{host}:{port}",
        namespace=namespace,
        pod=pod,
        token_file=token,
        ca_file=ca if os.path.exists(ca) else None,
        dump_dir=_dump_dir(env, checkpoint_root),
        poll=_poll(env),
    )


def _dump_dir(env: Dict[str, str], checkpoint_root: Optional[str]) -> str:
    d = env.get("FORGE_ML_DUMP_DIR", "").strip()
    if d:
        return d
    root = str(checkpoint_root or env.get("FORGE_CHECKPOINT_ROOT", "")).strip()
    if root.startswith("file://"):
        root = urllib.parse.unquote(urllib.parse.urlparse(root).path)
    if root and "://" not in root:
        return os.path.join(root, "dumps")
    return os.path.join(tempfile.gettempdir(), "forge-dumps")


def _poll(env: Dict[str, str]) -> float:
    raw = env.get("FORGE_ML_DUMP_POLL", "").strip()
    if not raw:
        return DEFAULT_POLL
    try:
        v = float(raw)
    except ValueError:
        raise ValueError(f"FORGE_ML_DUMP_POLL={raw!r} is not a number of seconds") from None
    return max(1.0, v)


@dataclass
class Dump:
    """One handled request: its action id and the files written."""

    request: str
    files: List[str] = field(default_factory=list)


class DumpWatcher:
    """Polls the pod's Events for dump requests and dumps each once.

    ``on_dump`` is called with each :class:`Dump` (the Run emits the log
    record). ``start()`` runs the watch on a daemon thread; ``poll_once()``
    is one poll, for callers and tests that drive it themselves."""

    def __init__(
        self,
        config: Config,
        rank: int,
        on_dump: Optional[Callable[[Dump], None]] = None,
        started: Optional[float] = None,
    ) -> None:
        self.config = config
        self.rank = int(rank)
        self.on_dump = on_dump
        #: Requests recorded before this (wall-clock) time are not dumped.
        self.started = time.time() if started is None else started
        self.handled: Dict[str, Dump] = {}
        self.stopped_reason = ""
        self._stop = threading.Event()
        self._thread: Optional[threading.Thread] = None
        self._warned: set = set()

    # -- the watch -----------------------------------------------------------

    def start(self) -> None:
        if self._thread is not None:
            return
        self._thread = threading.Thread(target=self._loop, name="reliant-forge-dump-watch", daemon=True)
        self._thread.start()

    def stop(self, timeout: float = 5.0) -> None:
        self._stop.set()
        if self._thread is not None and self._thread is not threading.current_thread():
            self._thread.join(timeout)

    def _loop(self) -> None:
        while not self._stop.is_set():
            self.poll_once()
            if self.stopped_reason:
                return
            self._stop.wait(self.config.poll)

    def poll_once(self) -> List[Dump]:
        """Read the pod's Events once and dump every new request. Never
        raises: a failure is logged (once per kind) and the next poll tries
        again; a refused credential stops the watch."""
        if self.stopped_reason:
            return []
        try:
            events = self._events()
        except urllib.error.HTTPError as e:
            if e.code in (401, 403):
                self.stopped_reason = f"HTTP {e.code}"
                _log.warning(
                    "reliant_forge.train: dump requests are not watched: the pod's ServiceAccount may not list "
                    "Events in namespace %s (HTTP %d). Grant it `events: list` there to let forge's remediation "
                    "executor request flight-recorder dumps (FORGE_ML_DUMP_REQUESTS=off silences this).",
                    self.config.namespace, e.code,
                )
                return []
            self._warn_once(f"http-{e.code}", "reading dump requests failed: HTTP %d", e.code)
            return []
        except Exception as e:  # noqa: BLE001 - the watch never fails training
            self._warn_once(type(e).__name__, "reading dump requests failed: %s", e)
            return []
        out = []
        for request in self._new_requests(events):
            dump = self.dump(request)
            self.handled[request] = dump
            out.append(dump)
            if self.on_dump is not None:
                try:
                    self.on_dump(dump)
                except Exception as e:  # noqa: BLE001
                    self._warn_once("on_dump", "recording a dump failed: %s", e)
        return out

    def _warn_once(self, key: str, msg: str, *args: Any) -> None:
        if key in self._warned:
            return
        self._warned.add(key)
        _log.warning("reliant_forge.train: " + msg, *args)

    def _events(self) -> List[Dict[str, Any]]:
        c = self.config
        selector = ",".join(
            [
                "involvedObject.kind=Pod",
                f"involvedObject.name={c.pod}",
                f"reason={EVENT_REASON}",
            ]
        )
        url = (
            f"{c.api.rstrip('/')}/api/v1/namespaces/{urllib.parse.quote(c.namespace)}/events"
            f"?fieldSelector={urllib.parse.quote(selector)}"
        )
        with open(c.token_file, encoding="utf-8") as f:
            token = f.read().strip()
        req = urllib.request.Request(url, headers={"Authorization": f"Bearer {token}", "Accept": "application/json"})
        ctx = None
        if url.startswith("https://"):
            ctx = ssl.create_default_context(cafile=c.ca_file) if c.ca_file else ssl.create_default_context()
        with urllib.request.urlopen(req, timeout=10, context=ctx) as resp:
            doc = json.load(resp)
        return list(doc.get("items") or [])

    def _new_requests(self, events: List[Dict[str, Any]]) -> List[str]:
        out: List[str] = []
        for ev in events:
            meta = ev.get("metadata") or {}
            request = (meta.get("annotations") or {}).get(ANNOTATION_DUMP_REQUEST, "")
            involved = ev.get("involvedObject") or {}
            if (
                not request
                or ev.get("reason") != EVENT_REASON
                or ev.get("action") != EVENT_ACTION
                or involved.get("name") != self.config.pod
                or request in self.handled
                or request in out
            ):
                continue
            at = _event_time(ev)
            # A second of grace: an Event's timestamps have whole seconds.
            if at is not None and at + 1 < self.started:
                continue
            out.append(request)
        return out

    # -- the dump ------------------------------------------------------------

    def dump(self, request: str) -> Dump:
        """Dump now for request: the stacks, and the flight recorder when
        there is one. Every file it wrote is in the result."""
        d = Dump(request=request)
        out_dir = os.path.join(self.config.dump_dir, _safe(request))
        try:
            os.makedirs(out_dir, exist_ok=True)
        except OSError as e:
            self._warn_once("dump-dir", "cannot create the dump directory %s: %s", out_dir, e)
            return d
        stacks = os.path.join(out_dir, f"rank-{self.rank}.stacks.txt")
        try:
            with open(stacks, "w", encoding="utf-8") as f:
                f.write(f"# reliant_forge.train dump for {request}, rank {self.rank}, pid {os.getpid()}\n")
                f.flush()
                faulthandler.dump_traceback(file=f, all_threads=True)
            d.files.append(stacks)
        except Exception as e:  # noqa: BLE001
            self._warn_once("stacks", "dumping the Python stacks failed: %s", e)
        d.files.extend(self._flight_recorder(out_dir))
        print(
            f"reliant_forge.train: dump request {request}: wrote {', '.join(d.files) or 'nothing'}",
            file=sys.stderr,
            flush=True,
        )
        return d

    def _flight_recorder(self, out_dir: str) -> List[str]:
        if "torch" not in sys.modules:
            return []
        pipe = os.environ.get("TORCH_NCCL_DEBUG_INFO_PIPE_FILE", "")
        if pipe:
            # PyTorch's documented trigger: a write to <prefix><rank>.pipe
            # makes the NCCL watchdog dump to TORCH_NCCL_DEBUG_INFO_TEMP_FILE.
            path = f"{pipe}{self.rank}.pipe"
            try:
                fd = os.open(path, os.O_WRONLY | os.O_NONBLOCK)
                try:
                    os.write(fd, b"1")
                finally:
                    os.close(fd)
                return [path]
            except OSError as e:
                self._warn_once("pipe", "triggering the flight recorder through %s failed: %s", path, e)
        try:
            from torch._C import _distributed_c10d as c10d  # type: ignore[import-not-found]
        except Exception:  # noqa: BLE001 - no distributed build
            return []
        fn = getattr(c10d, "_dump_nccl_trace", None)
        if fn is None:
            return []
        try:
            trace = fn()
        except Exception as e:  # noqa: BLE001 - not an NCCL process group
            self._warn_once("nccl-trace", "the NCCL flight recorder has nothing to dump: %s", e)
            return []
        path = os.path.join(out_dir, f"rank-{self.rank}.nccl_trace.pkl")
        try:
            with open(path, "wb") as f:
                f.write(trace if isinstance(trace, (bytes, bytearray)) else bytes(trace))
        except Exception as e:  # noqa: BLE001
            self._warn_once("nccl-write", "writing the NCCL flight recorder dump failed: %s", e)
            return []
        return [path]


def _event_time(ev: Dict[str, Any]) -> Optional[float]:
    for key in ("lastTimestamp", "eventTime", "firstTimestamp"):
        raw = ev.get(key)
        if not raw:
            continue
        try:
            return _dt.datetime.fromisoformat(str(raw).replace("Z", "+00:00")).timestamp()
        except ValueError:
            continue
    created = (ev.get("metadata") or {}).get("creationTimestamp")
    if created:
        try:
            return _dt.datetime.fromisoformat(str(created).replace("Z", "+00:00")).timestamp()
        except ValueError:
            return None
    return None


def _safe(name: str) -> str:
    return "".join(c if c.isalnum() or c in "-_." else "_" for c in name)[:128] or "request"
