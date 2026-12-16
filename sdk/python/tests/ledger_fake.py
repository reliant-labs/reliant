"""A fake training-run ledger: MlTrainingLedgerService's semantics
(forge docs/proposals/ml-training-ledger.md §4) over Connect's JSON protocol,
on http.server in a thread, with faults to inject."""

from __future__ import annotations

import json
import posixpath
import threading
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Dict, List, Optional, Tuple

SERVICE = "/controlplane.v1.MlTrainingLedgerService/"
TOKEN = "rlat_test_ledger_token"


class Ledger:
    """The tables, as the control plane keeps them, for one phase of runs."""

    def __init__(self) -> None:
        self.lock = threading.Lock()
        # run -> phase state
        self.phases: Dict[str, Dict[str, Any]] = {}
        # (run, incarnation) -> epoch
        self.epochs: Dict[Tuple[str, str], int] = {}
        # (run, step) -> published row
        self.published: Dict[Tuple[str, int], Dict[str, Any]] = {}
        self.refused: List[Dict[str, Any]] = []
        self.orphaned: List[Dict[str, Any]] = []
        self.ended: List[Dict[str, Any]] = []
        # run -> the newest Begin's root; (run, incarnation) -> its root
        self.roots: Dict[str, str] = {}
        self.inc_roots: Dict[Tuple[str, str], str] = {}

    def phase(self, run: str) -> Dict[str, Any]:
        return self.phases.setdefault(run, {"epoch": 0, "incarnation": "", "max_attempt": 0, "superseded_below": 0})

    def begin(self, b: Dict[str, Any]) -> Tuple[int, Any, Optional[str]]:
        run, attempt, inc = b["runId"], int(b["attempt"]), b["incarnation"]
        with self.lock:
            ph = self.phase(run)
            if (run, inc) in self.epochs:
                return 200, self._begun(run, self.epochs[(run, inc)]), None
            if attempt < ph["superseded_below"] or attempt < ph["max_attempt"]:
                return 400, {"code": "failed_precondition", "message": "a newer attempt has begun"}, "attempt_superseded"
            ph["epoch"] += 1
            ph["incarnation"], ph["max_attempt"] = inc, attempt
            self.epochs[(run, inc)] = ph["epoch"]
            self.roots[run] = self.inc_roots[(run, inc)] = b.get("checkpointRoot", "")
            return 200, self._begun(run, ph["epoch"]), None

    def _begun(self, run: str, epoch: int) -> Dict[str, Any]:
        out: Dict[str, Any] = {"epoch": str(epoch)}
        steps = [s for (r, s) in self.published if r == run]
        if steps:
            row = self.published[(run, max(steps))]
            out["resume"] = {"step": str(row["step"]), "attempt": row["attempt"], "uri": row["uri"],
                             "manifestDigest": row["manifestDigest"], "fence": row["fence"]}
        return out

    def publish(self, b: Dict[str, Any]) -> Tuple[int, Any, Optional[str]]:
        run, step, attempt = b["runId"], int(b["step"]), int(b["attempt"])
        with self.lock:
            ph = self.phase(run)
            root = self.inc_roots.get((run, b["incarnation"])) or self.roots.get(run, "")
            if not inside(b["uri"], root):
                return 400, {"code": "invalid_argument", "message": "uri outside the declared root"}, "checkpoint_uri_outside_root"
            row = {"step": step, "attempt": attempt, "uri": b["uri"], "manifestDigest": b["manifestDigest"],
                   "fence": b["fence"], "epoch": b.get("epoch"), "incarnation": b["incarnation"]}
            if b["fence"] == "ML_CHECKPOINT_FENCE_FILE":
                # A late file-fenced claim: published unless its attempt was
                # already superseded (decision 7).
                if attempt < ph["max_attempt"] or attempt < ph["superseded_below"]:
                    self.orphaned.append(row)
                    return 200, {"status": "ML_CHECKPOINT_STATUS_ORPHANED"}, None
            else:
                if (b.get("epoch") is None or int(b["epoch"]) != ph["epoch"] or b["incarnation"] != ph["incarnation"]
                        or attempt < ph["superseded_below"]):
                    self.refused.append(row)
                    return 400, {"code": "failed_precondition", "message": "a newer incarnation holds the fence"}, "attempt_fenced"
            have = self.published.get((run, step))
            if have is not None:
                if have["manifestDigest"] == row["manifestDigest"] and have["epoch"] == row["epoch"]:
                    return 200, {"status": "ML_CHECKPOINT_STATUS_DURABLE"}, None
                self.refused.append(row)
                return 400, {"code": "failed_precondition", "message": "step already published"}, "checkpoint_step_published"
            self.published[(run, step)] = row
            return 200, {"status": "ML_CHECKPOINT_STATUS_DURABLE"}, None

    def end(self, b: Dict[str, Any]) -> Tuple[int, Any, Optional[str]]:
        with self.lock:
            self.ended.append(b)
        return 200, {}, None


def inside(uri: str, root: str) -> bool:
    """The ledger's root check: same scheme and authority, and a normalised
    path at or beneath the root's at a "/" boundary."""
    u, r = urllib.parse.urlparse(uri), urllib.parse.urlparse(root)
    if not root or (u.scheme, u.netloc) != (r.scheme, r.netloc):
        return False
    up = posixpath.normpath(urllib.parse.unquote(u.path))
    rp = posixpath.normpath(urllib.parse.unquote(r.path)).rstrip("/")
    return up == rp or up.startswith(rp + "/")


class FakeLedger:
    """Serves a Ledger. ``fault`` injects: None, "unavailable" (503 every
    call), "unimplemented" (an older control plane), "drop_after_commit"
    (commit, then hang up once), "unauthenticated"."""

    def __init__(self) -> None:
        self.ledger = Ledger()
        self.fault: Optional[str] = None
        self.calls: List[str] = []
        fake = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *a: Any) -> None:  # quiet
                pass

            def do_POST(self) -> None:  # noqa: N802
                method = self.path[len(SERVICE):] if self.path.startswith(SERVICE) else ""
                body = json.loads(self.rfile.read(int(self.headers.get("Content-Length", 0))) or b"{}")
                fake.calls.append(method)
                if fake.fault == "unavailable":
                    return self._send(503, {"code": "unavailable", "message": "down"})
                if fake.fault == "unimplemented":
                    return self._send(404, {"code": "unimplemented", "message": "no such service"})
                if fake.fault == "unauthenticated" or self.headers.get("Authorization") != f"Bearer {TOKEN}":
                    return self._send(401, {"code": "unauthenticated", "message": "bad token"})
                handler = {"BeginMlAttempt": fake.ledger.begin, "PublishMlCheckpoint": fake.ledger.publish,
                           "EndMlAttempt": fake.ledger.end}.get(method)
                if handler is None:
                    return self._send(404, {"code": "unimplemented", "message": method})
                status, out, reason = handler(body)
                if fake.fault == "drop_after_commit":
                    fake.fault = None
                    self.close_connection = True
                    self.connection.close()
                    return
                self._send(status, out, reason)

            def _send(self, status: int, out: Any, reason: Optional[str] = None) -> None:
                data = json.dumps(out).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                if reason:
                    self.send_header("X-Forge-Error-Reason", reason)
                self.send_header("Content-Length", str(len(data)))
                self.end_headers()
                self.wfile.write(data)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()
