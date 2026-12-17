"""Dump requests (reliant_forge.train._dump): a fake API server holds the
Events forge's remediation executor records, and the watch dumps each request
for its own pod once, from inside the process. CPU only: torch's flight
recorder is stood in by a fake module."""

from __future__ import annotations

import datetime as dt
import json
import logging
import os
import sys
import threading
import time
import types
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from typing import Any, Dict, Iterator, List
from urllib.parse import parse_qs, urlparse

import pytest

from reliant_forge.train import _dump
from reliant_forge.train._dump import Config, DumpWatcher, config_from_env

from .train_helpers import Telemetry

POD = "train-workers-0-0-abcde"
NS = "research"


def _ts(offset: float = 0.0) -> str:
    t = dt.datetime.now(dt.timezone.utc) + dt.timedelta(seconds=offset)
    return t.strftime("%Y-%m-%dT%H:%M:%SZ")


def request_event(action_id: str, pod: str = POD, at: str = "", action: str = "dump") -> Dict[str, Any]:
    """The Event the executor's requestDump records (internal/mlremediator)."""
    at = at or _ts()
    return {
        "metadata": {
            "name": "forge-remediation-dump." + action_id[-8:],
            "namespace": NS,
            "annotations": {"forge.dev/remediation": action_id, "forge.dev/remediation-dump-request": action_id},
        },
        "involvedObject": {"kind": "Pod", "name": pod, "namespace": NS, "apiVersion": "v1"},
        "reason": "ForgeRemediation",
        "action": action,
        "type": "Normal",
        "firstTimestamp": at,
        "lastTimestamp": at,
        "count": 1,
    }


class FakeAPI:
    """GET /api/v1/namespaces/<ns>/events: the Events it holds that match
    the field selector, after checking the bearer."""

    def __init__(self) -> None:
        self.events: List[Dict[str, Any]] = []
        self.status = 200
        self.requests: List[Dict[str, Any]] = []
        api = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self) -> None:  # noqa: N802
                u = urlparse(self.path)
                sel = dict(p.split("=", 1) for p in parse_qs(u.query).get("fieldSelector", [""])[0].split(",") if p)
                api.requests.append({"path": u.path, "selector": sel, "auth": self.headers.get("Authorization")})
                if api.status != 200:
                    self.send_response(api.status)
                    self.end_headers()
                    return
                items = [
                    e
                    for e in api.events
                    if u.path == f"/api/v1/namespaces/{e['metadata']['namespace']}/events"
                    and sel.get("involvedObject.name", e["involvedObject"]["name"]) == e["involvedObject"]["name"]
                    and sel.get("reason", e["reason"]) == e["reason"]
                ]
                body = json.dumps({"kind": "EventList", "items": items}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_: Any) -> None:
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.url = f"http://127.0.0.1:{self.server.server_address[1]}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def api() -> Iterator[FakeAPI]:
    a = FakeAPI()
    try:
        yield a
    finally:
        a.close()


def config(api: FakeAPI, tmp_path: Path) -> Config:
    token = tmp_path / "token"
    token.write_text("sa-token\n", encoding="utf-8")
    return Config(api=api.url, namespace=NS, pod=POD, token_file=str(token), ca_file=None,
                  dump_dir=str(tmp_path / "dumps"), poll=1.0)


def busy_frame(ready: threading.Event, done: threading.Event) -> None:
    """A training loop's frame, so the stacks show it."""
    ready.set()
    done.wait(10)


def test_a_request_dumps_every_threads_stack_once(api: FakeAPI, tmp_path: Path) -> None:
    ready, done = threading.Event(), threading.Event()
    t = threading.Thread(target=busy_frame, args=(ready, done), daemon=True)
    t.start()
    ready.wait(5)
    try:
        api.events = [request_event("mlr-hang-1")]
        seen: List[_dump.Dump] = []
        w = DumpWatcher(config(api, tmp_path), rank=1, on_dump=seen.append, started=time.time() - 5)
        got = w.poll_once()
        assert [d.request for d in got] == ["mlr-hang-1"] and seen == got
        stacks = tmp_path / "dumps" / "mlr-hang-1" / "rank-1.stacks.txt"
        assert got[0].files == [str(stacks)]
        text = stacks.read_text(encoding="utf-8")
        assert "mlr-hang-1, rank 1" in text and "busy_frame" in text, text
        # The selector names the pod and the reason; the bearer is the
        # ServiceAccount token, re-read from its file.
        r = api.requests[-1]
        assert r["path"] == f"/api/v1/namespaces/{NS}/events" and r["auth"] == "Bearer sa-token"
        assert r["selector"] == {"involvedObject.kind": "Pod", "involvedObject.name": POD, "reason": "ForgeRemediation"}
        # Handled once: the Event is still there at the next poll.
        assert w.poll_once() == [] and len(seen) == 1
    finally:
        done.set()


def test_only_new_dump_requests_for_this_pod(api: FakeAPI, tmp_path: Path) -> None:
    started = time.time()
    api.events = [
        request_event("mlr-old", at=_ts(-120)),  # an earlier container of the pod
        request_event("mlr-other-pod", pod="train-workers-0-1-zzzzz"),
        request_event("mlr-restart", action="restart_workers"),
        request_event("mlr-new"),
    ]
    w = DumpWatcher(config(api, tmp_path), rank=0, started=started)
    assert [d.request for d in w.poll_once()] == ["mlr-new"]
    assert sorted(os.listdir(tmp_path / "dumps")) == ["mlr-new"]


def test_a_refused_service_account_stops_the_watch_once(api: FakeAPI, tmp_path: Path, caplog: Any) -> None:
    api.status = 403
    w = DumpWatcher(config(api, tmp_path), rank=0)
    with caplog.at_level(logging.WARNING, logger="reliant_forge.train"):
        assert w.poll_once() == []
        n = len(api.requests)
        assert w.poll_once() == [] and len(api.requests) == n
    assert w.stopped_reason == "HTTP 403"
    assert sum("may not list Events" in r.getMessage() for r in caplog.records) == 1


def test_an_unreachable_api_server_never_raises(tmp_path: Path) -> None:
    token = tmp_path / "token"
    token.write_text("t", encoding="utf-8")
    cfg = Config(api="http://127.0.0.1:1", namespace=NS, pod=POD, token_file=str(token), ca_file=None,
                 dump_dir=str(tmp_path), poll=1.0)
    w = DumpWatcher(cfg, rank=0)
    assert w.poll_once() == [] and w.poll_once() == [] and not w.stopped_reason


def fake_torch(monkeypatch: Any, trace: bytes) -> None:
    c10d = types.SimpleNamespace(_dump_nccl_trace=lambda: trace)
    torch = types.ModuleType("torch")
    c = types.ModuleType("torch._C")
    c._distributed_c10d = c10d  # type: ignore[attr-defined]
    torch._C = c  # type: ignore[attr-defined]
    monkeypatch.setitem(sys.modules, "torch", torch)
    monkeypatch.setitem(sys.modules, "torch._C", c)
    monkeypatch.setitem(sys.modules, "torch._C._distributed_c10d", c10d)


def test_the_nccl_flight_recorder_is_dumped_beside_the_stacks(api: FakeAPI, tmp_path: Path, monkeypatch: Any) -> None:
    monkeypatch.delenv("TORCH_NCCL_DEBUG_INFO_PIPE_FILE", raising=False)
    fake_torch(monkeypatch, b"\x80pickled-trace")
    api.events = [request_event("mlr-straggler")]
    (d,) = DumpWatcher(config(api, tmp_path), rank=3, started=time.time() - 5).poll_once()
    trace = tmp_path / "dumps" / "mlr-straggler" / "rank-3.nccl_trace.pkl"
    assert str(trace) in d.files and trace.read_bytes() == b"\x80pickled-trace"


def test_the_debug_pipe_is_pytorchs_trigger_when_set(api: FakeAPI, tmp_path: Path, monkeypatch: Any) -> None:
    fake_torch(monkeypatch, b"unused")
    prefix = str(tmp_path / "nccl_trace_rank_")
    pipe = prefix + "2.pipe"
    os.mkfifo(pipe)
    monkeypatch.setenv("TORCH_NCCL_DEBUG_INFO_PIPE_FILE", prefix)
    # PyTorch's watchdog holds the read end open: open it before the poll, so
    # the write always finds a reader (no thread, no startup race).
    rfd = os.open(pipe, os.O_RDONLY | os.O_NONBLOCK)
    try:
        api.events = [request_event("mlr-pipe")]
        (d,) = DumpWatcher(config(api, tmp_path), rank=2, started=time.time() - 5).poll_once()
        assert pipe in d.files
        assert os.read(rfd, 16) == b"1"
    finally:
        os.close(rfd)
    assert not (tmp_path / "dumps" / "mlr-pipe" / "rank-2.nccl_trace.pkl").exists()


def test_a_debug_pipe_without_a_reader_falls_back_to_the_trace_file(
    api: FakeAPI, tmp_path: Path, monkeypatch: Any
) -> None:
    fake_torch(monkeypatch, b"\x80fallback-trace")
    prefix = str(tmp_path / "nccl_trace_rank_")
    pipe = prefix + "2.pipe"
    os.mkfifo(pipe)  # no reader: the nonblocking write is ENXIO
    monkeypatch.setenv("TORCH_NCCL_DEBUG_INFO_PIPE_FILE", prefix)
    api.events = [request_event("mlr-nopipe")]
    (d,) = DumpWatcher(config(api, tmp_path), rank=2, started=time.time() - 5).poll_once()
    trace = tmp_path / "dumps" / "mlr-nopipe" / "rank-2.nccl_trace.pkl"
    assert pipe not in d.files
    assert str(trace) in d.files and trace.read_bytes() == b"\x80fallback-trace"


def test_config_from_env_only_inside_a_pod(tmp_path: Path, monkeypatch: Any) -> None:
    assert config_from_env("auto", env={}) is None  # no API server address
    assert config_from_env("off", env={"KUBERNETES_SERVICE_HOST": "10.0.0.1"}) is None
    with pytest.raises(ValueError, match="FORGE_ML_DUMP_REQUESTS"):
        config_from_env("always", env={})
    sa = tmp_path / "sa"
    sa.mkdir()
    (sa / "token").write_text("t", encoding="utf-8")
    (sa / "namespace").write_text(NS, encoding="utf-8")
    monkeypatch.setattr(_dump, "_SA_DIR", str(sa))
    env = {"KUBERNETES_SERVICE_HOST": "fd00::1", "KUBERNETES_SERVICE_PORT": "443", "HOSTNAME": POD,
           "FORGE_CHECKPOINT_ROOT": "file:///ckpt/run", "FORGE_ML_DUMP_POLL": "5"}
    cfg = config_from_env(None, env=env)
    assert cfg is not None
    assert (cfg.api, cfg.namespace, cfg.pod, cfg.dump_dir, cfg.poll, cfg.ca_file) == (
        "https://[fd00::1]:443", NS, POD, "/ckpt/run/dumps", 5.0, None)
    cfg = config_from_env(None, env={**env, "POD_NAME": "p", "POD_NAMESPACE": "n", "FORGE_ML_DUMP_DIR": "/d"})
    assert cfg is not None and (cfg.pod, cfg.namespace, cfg.dump_dir) == ("p", "n", "/d")


def test_a_run_records_each_dump_as_a_log_record(api: FakeAPI, tmp_path: Path, monkeypatch: Any) -> None:
    tel = Telemetry()
    cfg = config(api, tmp_path)
    monkeypatch.setattr("reliant_forge.train._run.dump_config", lambda mode, root: None if mode == "off" else cfg)
    api.events = [request_event("mlr-run")]
    run = tel.init(rank=0, world_size=1, attempt=2)
    try:
        assert run._dumps is not None
        deadline = time.time() + 10
        while time.time() < deadline and not run._dumps.handled:
            time.sleep(0.05)
        assert "mlr-run" in run._dumps.handled
    finally:
        run.close()
    recs = [r for r in tel.log_records() if (getattr(r, "event_name", None) or (r.attributes or {}).get("event.name")) == "ml.attempt.dump"]
    assert len(recs) == 1
    attrs = dict(recs[0].attributes or {})
    assert attrs["ml.attempt.dump.request"] == "mlr-run" and attrs["ml.rank"] == 0
    assert list(attrs["ml.attempt.dump.files"]) == [str(tmp_path / "dumps" / "mlr-run" / "rank-0.stacks.txt")]
    assert recs[0].body["request"] == "mlr-run"
    off = tel.init(rank=0, world_size=1, dump_requests="off")
    try:
        assert off._dumps is None
    finally:
        off.close()
