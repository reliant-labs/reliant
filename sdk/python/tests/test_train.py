"""reliant_forge.train against forge's slice-T contract (§2 identity, §3
telemetry, §4 checkpoints)."""

from __future__ import annotations

import inspect
import json
import subprocess
import sys
import threading
import warnings

import pytest

from reliant_forge import train
from reliant_forge.train import _attrs as A
from reliant_forge.train._checkpoint import CheckpointStore
from reliant_forge.train._identity import resolve

from .train_helpers import Telemetry

ENV_KEYS = ("FORGE_RUN", "FORGE_ATTEMPT", "FORGE_RESTART_ATTEMPT", "RANK", "WORLD_SIZE", "LOCAL_RANK",
            "FORGE_CHECKPOINT_ROOT", "FORGE_CHECKPOINT_DIR", "FORGE_RESUME_FROM", "FORGE_RESUME_ATTEMPT",
            "FORGE_SKIP_DATA")


@pytest.fixture(autouse=True)
def clean_env(monkeypatch):
    for k in ENV_KEYS:
        monkeypatch.delenv(k, raising=False)


@pytest.fixture
def tel():
    t = Telemetry()
    yield t
    for p in (t.tp, t.mp, t.lp):
        p.shutdown()


# -- §2 identity ---------------------------------------------------------------


@pytest.mark.parametrize(
    "env,want_attempt",
    [
        ({}, 1),
        ({"FORGE_RESTART_ATTEMPT": "0"}, 1),
        ({"FORGE_RESTART_ATTEMPT": "2"}, 3),
        ({"FORGE_ATTEMPT": "5", "FORGE_RESTART_ATTEMPT": "0"}, 5),
    ],
)
def test_attempt_precedence(env, want_attempt):
    ident = resolve(env={"FORGE_RUN": "u", **env})
    assert ident.attempt == want_attempt


def test_identity_from_env():
    ident = resolve(env={"FORGE_RUN": "uid-1", "RANK": "3", "WORLD_SIZE": "4", "LOCAL_RANK": "1"})
    assert (ident.run_id, ident.rank, ident.world_size, ident.local_rank, ident.tracked) == ("uid-1", 3, 4, 1, True)


def test_explicit_arguments_win():
    ident = resolve(run_id="x", attempt=7, rank=0, world_size=2, env={"FORGE_RUN": "u", "FORGE_ATTEMPT": "2"})
    assert (ident.run_id, ident.attempt, ident.world_size) == ("x", 7, 2)


def test_untracked_run_warns_and_generates_an_id():
    with warnings.catch_warnings(record=True) as w:
        warnings.simplefilter("always")
        ident = resolve(env={})
    assert not ident.tracked and ident.run_id
    assert any("FORGE_RUN" in str(x.message) for x in w)


def test_rank_outside_world_size_is_refused():
    with pytest.raises(ValueError):
        resolve(env={"FORGE_RUN": "u", "RANK": "2", "WORLD_SIZE": "2"})


# -- §3 telemetry: the contract table ------------------------------------------

#: name -> (unit, kind, attribute keys beyond the run attributes)
CONTRACT_METRICS = {
    "ml.train.step": ("{step}", "Gauge", {"ml.rank"}),
    "ml.train.steps.total": ("{step}", "Gauge", set()),
    "ml.train.step.duration": ("s", "Histogram", {"ml.step.phase"}),  # and the whole step with none
    "ml.train.rank.step.duration": ("s", "Histogram", {"ml.rank"}),  # and data_wait, comm_exposed with ml.step.phase
    "ml.train.tokens": ("{token}", "Sum", set()),
    "ml.train.samples": ("{sample}", "Sum", set()),
    "ml.checkpoint.duration": ("s", "Histogram", {"ml.checkpoint.op"}),
    "ml.checkpoint.bytes": ("By", "Sum", {"ml.checkpoint.op"}),
    "ml.checkpoint.step": ("{step}", "Gauge", set()),
    "ml.train.heartbeat": ("s", "Gauge", {"ml.rank"}),
}

RUN_ATTRS = {"ml.run.id", "ml.attempt", "ml.world_size"}


def _exercise(run):
    run.set_total_steps(10)
    with run.step(0):
        with run.phase("forward"):
            pass
        with run.phase("backward"):
            pass
    run.add_tokens(128)
    run.add_samples(4)
    run.checkpoints.save(0, b"state")
    run.checkpoints.load()


def test_every_contract_instrument(tel, tmp_path):
    run = tel.init(checkpoint_root=tmp_path)
    _exercise(run)
    got = tel.metrics()
    assert set(got) == set(CONTRACT_METRICS), "instrument set drifted from contract §3"
    for name, (unit, kind, keys) in CONTRACT_METRICS.items():
        m = got[name]
        assert m.unit == unit, name
        assert type(m.data).__name__ == kind, name
        for p in m.data.data_points:
            extra = set(p.attributes) - RUN_ATTRS
            # Explicit providers: run attributes ride on every point.
            assert RUN_ATTRS <= set(p.attributes), name
            if name == "ml.train.step.duration":
                assert extra in (set(), {"ml.step.phase"}), extra
            elif name == "ml.train.rank.step.duration":
                assert extra in ({"ml.rank"}, {"ml.rank", "ml.step.phase"}), extra
            else:
                assert extra == keys, (name, extra)
    phases = {p.attributes.get("ml.step.phase") for p in tel.points("ml.train.step.duration")}
    assert phases == {None, "forward", "backward"}
    ops = {p.attributes["ml.checkpoint.op"] for p in tel.points("ml.checkpoint.duration")}
    assert ops == {"save", "publish", "load"}
    assert all(p.attributes["ml.rank"] == 0 for p in tel.points("ml.train.rank.step.duration"))


def test_phase_set_is_closed(tel):
    run = tel.init()
    with pytest.raises(ValueError):
        with run.phase("warmup"):
            pass
    assert A.PHASES == {"data_wait", "forward", "backward", "optimizer", "comm_exposed", "checkpoint", "eval", "other"}


def test_step_span_first_then_every_nth(tel):
    run = tel.init(step_span_every=5)
    for s in run.steps(3, 12):
        pass
    steps = [s.attributes["ml.train.step"] for s in tel.ended("ml.train.step")]
    assert steps == [3, 5, 10]
    for s in tel.ended("ml.train.step"):
        assert s.attributes["ml.rank"] == 0
        assert s.attributes["ml.run.id"] == "run-uid"


def test_step_log_record_shape(tel):
    run = tel.init(attempt=2)
    run.log(7, {"train/loss": 1.5}, grad_norm=0.25, lr=3e-4, note="skip-me")
    (rec,) = tel.log_records()
    assert rec.event_name == "ml.train.step"
    assert rec.attributes["ml.train.step"] == 7
    assert rec.attributes["ml.rank"] == 0
    assert rec.attributes["ml.attempt"] == 2
    assert dict(rec.body) == {"train/loss": 1.5, "grad_norm": 0.25, "lr": 3e-4}


def test_step_log_record_on_an_old_sdk_keeps_the_run_resource(monkeypatch):
    """OpenTelemetry before 1.35 (Ray's images ship 1.34) has no event name
    and passes an SDK record through as built: the record must carry the
    provider's resource and the trace ids, or it ships without the run (or
    fails to export). Runs only where such an SDK is installed."""
    from opentelemetry.sdk import _logs as sdk_logs

    if not hasattr(sdk_logs, "LogRecord") or "resource" not in inspect.signature(sdk_logs.LogRecord.__init__).parameters:
        pytest.skip("OpenTelemetry >= 1.35: log records take the resource from the logger")
    from reliant_forge.train import _setup
    from reliant_forge.train._setup import build_providers

    from .train_helpers import InMemoryLogExporter

    monkeypatch.setattr(_setup, "_EVENT_NAME_SUPPORTED", None)
    logs = InMemoryLogExporter()
    providers = build_providers({"ml.run.id": "r", "ml.attempt": 1, "ml.world_size": 1}, log_exporter=logs)
    from reliant_forge.train._run import Run

    run = Run(resolve(run_id="r", env={}), providers)
    with run.step(1):
        run.log(1, loss=0.5)
    run.flush()
    rec = logs.get_finished_logs()[0].log_record
    assert rec.resource.attributes["ml.run.id"] == "r"
    assert rec.attributes["event.name"] == "ml.train.step" and rec.span_id
    run.close()


def test_only_the_log_rank_emits_scalars(tel):
    run = tel.init(rank=1, world_size=2)
    run.log(1, loss=1.0)
    assert tel.log_records() == []
    run2 = tel.init(rank=1, world_size=2, log_rank=None)
    run2.log(1, loss=1.0)
    assert len(tel.log_records()) == 1


def test_run_params_record_with_mesh(tel):
    tel.init(rank=5, world_size=8, mesh={"dp": 2, "tp": 4}, params={"lr": 0.1, "model": "mlp"})
    (rec,) = tel.log_records()
    assert rec.event_name == "ml.run.params"
    assert rec.attributes["ml.rank"] == 5
    body = dict(rec.body)
    assert body["mesh.dp"] == 2 and body["mesh.tp"] == 4
    assert (body["mesh.coord.dp"], body["mesh.coord.tp"]) == (1, 1)
    assert body["world_size"] == 8 and body["lr"] == 0.1 and body["model"] == "mlp"


def test_configure_puts_the_run_on_the_resource(monkeypatch):
    from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

    from reliant_forge.train._run import Run
    from reliant_forge.train._setup import build_providers

    monkeypatch.setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=trainer")
    spans = InMemorySpanExporter()
    attrs = {"ml.run.id": "r", "ml.attempt": 3, "ml.world_size": 1}
    providers = build_providers(attrs, span_exporter=spans)
    run = Run(resolve(run_id="r", attempt=3, env={}), providers)
    with run.step(1):
        pass
    run.close()
    (span,) = spans.get_finished_spans()
    res = dict(span.resource.attributes)
    assert res["ml.run.id"] == "r" and res["ml.attempt"] == 3 and res["service.name"] == "trainer"
    # On the resource, so not repeated on the span; ml.rank stays a span attribute.
    assert "ml.run.id" not in span.attributes and span.attributes["ml.rank"] == 0


def test_goodput_is_local_only(tel):
    run = tel.init()
    with run.step(0):
        pass
    assert 0.0 <= run.goodput() <= 1.0
    assert not any("goodput" in n for n in tel.metrics())


def test_core_imports_without_torch():
    code = (
        "import sys\n"
        "for m in ('torch', 'transformers', 'lightning', 'pytorch_lightning', 'ray'): sys.modules[m] = None\n"
        "from reliant_forge import train\n"
        "r = train.init(run_id='x', configure=False)\n"
        "with r.step(0): pass\n"
        "assert 'torch' not in [m for m in sys.modules if sys.modules[m] is not None]\n"
        "try:\n"
        "    import reliant_forge.train.lightning\n"
        "except ImportError: pass\n"
        "else: raise AssertionError('reliant_forge.train.lightning imported without lightning')\n"
    )
    subprocess.run([sys.executable, "-c", code], check=True)


# -- §4 checkpoints --------------------------------------------------------------


def test_layout_manifest_and_publish(tel, tmp_path):
    run = tel.init(attempt=1, checkpoint_root=tmp_path)
    res = run.checkpoints.save(10, b"hello")
    assert res.published and not res.fenced
    d = tmp_path / "attempt-1" / "step-10"
    assert (d / "shard-0.pt").read_bytes() == b"hello"
    done = json.loads((d / "shard-0.done").read_text())
    assert done["bytes"] == 5 and len(done["sha256"]) == 64
    manifest = json.loads((d / "manifest.json").read_text())
    assert manifest["shards"][0]["sha256"] == done["sha256"]
    pub = json.loads((tmp_path / "published" / "step-10.json").read_text())
    assert pub["attempt"] == 1 and pub["step"] == 10 and pub["manifest_digest"].startswith("sha256:")
    assert (tmp_path / "EPOCH").read_text().strip() == "1"
    (span,) = tel.ended("ml.checkpoint.save")
    assert span.attributes["ml.checkpoint.published"] is True
    assert span.attributes["ml.checkpoint.fenced"] is False
    assert span.attributes["ml.checkpoint.step"] == 10
    assert span.attributes["ml.checkpoint.manifest_digest"] == pub["manifest_digest"]
    assert [p.value for p in tel.points("ml.checkpoint.step")] == [10]


def test_epoch_fencing_between_attempts(tel, tmp_path):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    assert a1.checkpoints.save(5, b"one").published
    a2 = tel.init(attempt=2, checkpoint_root=tmp_path)  # raises EPOCH to 2
    assert (tmp_path / "EPOCH").read_text().strip() == "2"
    with pytest.raises(train.StaleAttemptError):
        a1.checkpoints.save(6, b"stale")
    assert not (tmp_path / "published" / "step-6.json").exists()
    assert (tmp_path / "attempt-1" / "step-6" / "manifest.json").exists()  # an orphan
    stale = [s for s in tel.ended("ml.checkpoint.save") if s.attributes["ml.checkpoint.step"] == 6]
    assert stale[0].attributes["ml.checkpoint.fenced"] is True
    assert stale[0].attributes["ml.checkpoint.published"] is False
    assert a2.checkpoints.save(6, b"two").published
    assert json.loads((tmp_path / "published" / "step-6.json").read_text())["attempt"] == 2
    # EPOCH never goes down.
    tel.init(attempt=1, checkpoint_root=tmp_path)
    assert (tmp_path / "EPOCH").read_text().strip() == "2"


def test_epoch_read_maximum_write_is_serialized(tel, tmp_path, monkeypatch):
    import fcntl
    from concurrent.futures import ThreadPoolExecutor
    from threading import Event

    from reliant_forge.train._checkpoint import CheckpointStore

    older = tel.init(attempt=1, checkpoint_root=tmp_path).checkpoints
    newer = tel.init(attempt=2, checkpoint_root=tmp_path).checkpoints
    (tmp_path / "EPOCH").write_text("0\n")
    read_started, contender_started, release_read = Event(), Event(), Event()
    epoch, flock = CheckpointStore.epoch, fcntl.flock

    def paused_epoch(store):
        cur = epoch(store)
        if store is older:
            read_started.set()
            assert release_read.wait(5)
        return cur

    def observed_flock(file, operation):
        if operation == fcntl.LOCK_EX and read_started.is_set() and not release_read.is_set():
            # The older reader must hold the filesystem lock while paused.
            with pytest.raises(BlockingIOError):
                flock(file, fcntl.LOCK_EX | fcntl.LOCK_NB)
            contender_started.set()
        return flock(file, operation)

    monkeypatch.setattr(CheckpointStore, "epoch", paused_epoch)
    monkeypatch.setattr(fcntl, "flock", observed_flock)
    with ThreadPoolExecutor(max_workers=2) as pool:
        first = pool.submit(older.raise_epoch)
        try:
            assert read_started.wait(5)
            second = pool.submit(newer.raise_epoch)
            assert contender_started.wait(5)
        finally:
            release_read.set()
        assert first.result(timeout=5) == 1
        assert second.result(timeout=5) == 2
    assert older.raise_epoch() == 2
    assert epoch(older) == 2


@pytest.mark.parametrize("on_stale", ["raise", "log"])
@pytest.mark.parametrize("world", [1, 2])
def test_duplicate_save_preserves_published_contents(tel, tmp_path, on_stale, world):
    runs = [tel.init(attempt=1, rank=r, world_size=world, checkpoint_root=tmp_path,
                     on_stale=on_stale) for r in range(world)]
    for run in reversed(runs):
        run.checkpoints.save(1, f"original-{run.identity.rank}".encode())
    original = {p: p.read_bytes() for p in tmp_path.rglob("*") if p.is_file()}
    for run in runs:
        if on_stale == "raise":
            with pytest.raises(train.StaleAttemptError):
                run.checkpoints.save(1, b"replacement")
        else:
            assert run.checkpoints.save(1, b"replacement").fenced
        assert run.checkpoints.load() == f"original-{run.identity.rank}".encode()
    assert {p: p.read_bytes() for p in original} == original


def test_concurrent_duplicate_save_cannot_replace_reserved_shard(tel, tmp_path):
    from concurrent.futures import ThreadPoolExecutor
    from threading import Event

    run = tel.init(checkpoint_root=tmp_path)
    writing, release = Event(), Event()

    def writer(file):
        writing.set()
        assert release.wait(5)
        file.write(b"original")

    with ThreadPoolExecutor(max_workers=1) as pool:
        first = pool.submit(run.checkpoints.save, 1, writer)
        try:
            assert writing.wait(5)
            with pytest.raises(train.StaleAttemptError):
                run.checkpoints.save(1, b"replacement")
        finally:
            release.set()
        assert first.result(timeout=5).published
    assert run.checkpoints.load() == b"original"


def test_stale_can_be_logged_instead_of_raised(tel, tmp_path):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path, on_stale="log")
    tel.init(attempt=2, checkpoint_root=tmp_path)
    res = a1.checkpoints.save(1, b"x")
    assert res.published is False and res.fenced is True


def test_partial_checkpoint_is_never_published(tel, tmp_path):
    r1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=tmp_path)
    r1.checkpoints.save(3, b"rank1")  # rank 1 never publishes
    # Rank 0 of a 3-rank world: rank 2's shard never arrives.
    r0 = tel.init(attempt=1, rank=0, world_size=3, checkpoint_root=tmp_path)
    r0.checkpoints.barrier_timeout = 0.2
    with pytest.raises(train.IncompleteCheckpointError):
        r0.checkpoints.save(3, b"rank0")
    assert not (tmp_path / "published" / "step-3.json").exists()
    assert not (tmp_path / "attempt-1" / "step-3" / "manifest.json").exists()


def test_two_ranks_publish_after_every_done(tel, tmp_path):
    r1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=tmp_path)
    r0 = tel.init(attempt=1, rank=0, world_size=2, checkpoint_root=tmp_path)
    assert r1.checkpoints.save(4, b"b").published is None
    res = r0.checkpoints.save(4, b"a")
    assert res.published and res.bytes == 2
    ckpt = r0.checkpoints.latest_published()
    assert r0.checkpoints.load(ckpt) == b"a" and r1.checkpoints.load(ckpt) == b"b"


def test_resume_picks_newest_published(tel, tmp_path):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    a1.checkpoints.save(10, {"w": 1})
    a1.checkpoints.save(20, {"w": 2})
    a2 = tel.init(attempt=2, checkpoint_root=tmp_path)
    with pytest.raises(train.StaleAttemptError):
        a1.checkpoints.save(30, {"w": 3})  # fenced: not a resume candidate
    ckpt = a2.checkpoints.latest_published()
    assert (ckpt.step, ckpt.attempt) == (20, 1)
    assert a2.checkpoints.load() == {"w": 2}
    (span,) = tel.ended("ml.checkpoint.load")
    assert span.attributes["ml.checkpoint.step"] == 20
    assert span.attributes["ml.checkpoint.attempt"] == 1
    assert span.attributes["ml.checkpoint.bytes"] > 0


def test_resume_from_override(tel, tmp_path, monkeypatch):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    a1.checkpoints.save(1, b"first")
    a1.checkpoints.save(2, b"second")
    monkeypatch.setenv("FORGE_RESUME_FROM", str(tmp_path / "published" / "step-1.json"))
    assert a1.checkpoints.load() == b"first"


def test_nothing_published_loads_none(tel, tmp_path):
    run = tel.init(checkpoint_root=tmp_path)
    assert run.checkpoints.latest_published() is None and run.checkpoints.load() is None


def test_corrupt_shard_is_refused(tel, tmp_path):
    run = tel.init(checkpoint_root=tmp_path)
    run.checkpoints.save(1, b"good")
    (tmp_path / "attempt-1" / "step-1" / "shard-0.pt").write_bytes(b"evil")
    with pytest.raises(train.CheckpointError):
        run.checkpoints.load()


def test_checkpoint_root_from_env(tel, tmp_path, monkeypatch):
    monkeypatch.setenv("FORGE_CHECKPOINT_ROOT", str(tmp_path))
    monkeypatch.setenv("FORGE_RESTART_ATTEMPT", "3")
    tel.init()
    assert (tmp_path / "EPOCH").read_text().strip() == "4"


def test_no_checkpoint_root_is_a_clear_error(tel):
    with pytest.raises(RuntimeError, match="FORGE_CHECKPOINT_ROOT"):
        tel.init().checkpoints


def test_rewind_env_applies_to_its_attempt_only(tel, tmp_path, monkeypatch):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    a1.checkpoints.save(100, b"at-100")
    a1.checkpoints.save(200, b"at-200")
    # ML remediation's rewind: attempt 2 resumes from step 100, skipping 100:150.
    monkeypatch.setenv("FORGE_RESUME_FROM", str(tmp_path / "published" / "step-100.json"))
    monkeypatch.setenv("FORGE_RESUME_ATTEMPT", "2")
    monkeypatch.setenv("FORGE_SKIP_DATA", "100:150")
    a2 = tel.init(attempt=2, checkpoint_root=tmp_path)
    assert a2.checkpoints.load() == b"at-100"
    assert a2.skip_data == (100, 150)
    # A later restart (the ConfigMap is still mounted) resumes as usual, but
    # never from step 200: the rewind discarded it, and attempt 2 crashed
    # before saving anything.
    a3 = tel.init(attempt=3, checkpoint_root=tmp_path)
    assert a3.checkpoints.latest_published().step == 100
    assert a3.checkpoints.load() == b"at-100"
    assert a3.skip_data is None
    # New checkpoints on the replacement timeline remain eligible.
    a3.checkpoints.save(150, b"replacement-150")
    assert tel.init(attempt=4, checkpoint_root=tmp_path).checkpoints.load() == b"replacement-150"


def test_a_rewound_attempt_saves_the_discarded_steps_again(tel, tmp_path, monkeypatch):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    for step in (100, 200, 300):
        a1.checkpoints.save(step, f"a1-{step}".encode())
    monkeypatch.setenv("FORGE_RESUME_FROM", str(tmp_path / "published" / "step-100.json"))
    monkeypatch.setenv("FORGE_RESUME_ATTEMPT", "2")
    a2 = tel.init(attempt=2, checkpoint_root=tmp_path)
    store = a2.checkpoints
    # The discarded records leave published/ for orphaned/.
    assert [c.step for c in store.published()] == [100]
    assert sorted(p.name for p in (tmp_path / "orphaned").iterdir()) == ["step-200.json", "step-300.json"]
    assert store.load() == b"a1-100"
    assert store.save(200, b"a2-200").published
    a3 = tel.init(attempt=3, checkpoint_root=tmp_path)
    got = a3.checkpoints.latest_published()
    assert (got.step, got.attempt) == (200, 2) and a3.checkpoints.load() == b"a2-200"


def test_orphaning_never_moves_a_record_published_after_it_was_inspected(tel, tmp_path, monkeypatch):
    """A stale rank-0 initializer (attempt 2, after attempt 3 began) inspects
    attempt 1's discarded step-200 record; attempt 3 publishes its own step
    200 right then. The publish waits for the move (both hold the records
    lock), and the newer record is never moved."""
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    for step in (100, 200):
        a1.checkpoints.save(step, f"a1-{step}".encode())
    a3 = tel.init(attempt=3, checkpoint_root=tmp_path).checkpoints
    newer = {"attempt": 3, "step": 200, "manifest": "attempt-3/step-200/manifest.json",
             "manifest_digest": "sha256:" + "0" * 64}
    monkeypatch.setenv("FORGE_RESUME_FROM", str(tmp_path / "published" / "step-100.json"))
    monkeypatch.setenv("FORGE_RESUME_ATTEMPT", "2")
    inspect = CheckpointStore._read_record
    published = threading.Event()
    publisher = []

    def inspect_then_publish(self, path):
        rec = inspect(self, path)
        if path.name == "step-200.json" and not publisher:
            # Between this inspection and the move, attempt 3 publishes.
            t = threading.Thread(target=lambda: (a3._write_record(200, newer, replace=True), published.set()))
            publisher.append(t)
            t.start()
            assert not published.wait(0.5), "a publish changed published/ between inspection and removal"
        return rec

    monkeypatch.setattr(CheckpointStore, "_read_record", inspect_then_publish)
    tel.init(attempt=2, checkpoint_root=tmp_path).checkpoints
    publisher[0].join(10)
    assert published.is_set()
    assert json.loads((tmp_path / "published" / "step-200.json").read_text()) == newer
    assert json.loads((tmp_path / "orphaned" / "step-200.json").read_text())["attempt"] == 1

def test_skip_data_is_validated(tel, monkeypatch):
    monkeypatch.setenv("FORGE_SKIP_DATA", "150:100")
    run = tel.init(attempt=1)
    with pytest.raises(ValueError):
        run.skip_data
