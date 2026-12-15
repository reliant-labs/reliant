"""reliant_forge.train's checkpoints against a training-run ledger (forge
docs/proposals/ml-training-ledger.md §4): the ledger fence, isolation per
incarnation, degradation to the file fence and its reconciliation, strict
mode, and resume bound to the run's own storage."""

from __future__ import annotations

import json
import logging
import os
import signal
import socket
import subprocess
import sys
import textwrap
import time
from pathlib import Path

import pytest

from reliant_forge import train
from reliant_forge.train import _ledger as L

from .ledger_fake import TOKEN, FakeLedger
from .train_helpers import Telemetry

ENV_KEYS = ("FORGE_RUN", "FORGE_ATTEMPT", "FORGE_RESTART_ATTEMPT", "RANK", "WORLD_SIZE", "LOCAL_RANK",
            "FORGE_CHECKPOINT_ROOT", "FORGE_CHECKPOINT_DIR", "FORGE_RESUME_FROM", "FORGE_ML_LEDGER",
            "FORGE_ML_LEDGER_URL", "FORGE_ML_LEDGER_TOKEN_FILE", "FORGE_ML_LEDGER_TIMEOUT", "FORGE_INCARNATION",
            "FORGE_RESUME_ATTEMPT", "FORGE_SKIP_DATA")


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


@pytest.fixture
def fake():
    f = FakeLedger()
    yield f
    f.close()


def _closed_port_url() -> str:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return f"http://127.0.0.1:{port}"


@pytest.fixture
def ledger_env(monkeypatch, tmp_path, fake):
    """Configure the ledger through the env, as forge's runtime does."""
    tok = tmp_path / "ledger-token"
    tok.write_text(TOKEN + "\n")

    def configure(url=None, timeout="1"):
        monkeypatch.setenv("FORGE_ML_LEDGER_URL", url or fake.url)
        monkeypatch.setenv("FORGE_ML_LEDGER_TOKEN_FILE", str(tok))
        monkeypatch.setenv("FORGE_ML_LEDGER_TIMEOUT", timeout)

    configure()
    return configure


def _root(tmp_path: Path) -> Path:
    return tmp_path / "ckpt"


# -- configuration ---------------------------------------------------------------


def test_config_needs_url_and_token_file():
    assert not L.config_from_env(env={}).configured
    assert not L.config_from_env(env={"FORGE_ML_LEDGER_URL": "https://cp"}).configured
    on = {"FORGE_ML_LEDGER_URL": "https://cp/", "FORGE_ML_LEDGER_TOKEN_FILE": "/t"}
    cfg = L.config_from_env(env=on)
    assert cfg.configured and cfg.url == "https://cp" and cfg.timeout == 30.0 and cfg.mode == "auto"
    assert not L.config_from_env(env={**on, "FORGE_ML_LEDGER": "off"}).configured
    assert not L.config_from_env("off", env=on).configured
    with pytest.raises(ValueError):
        L.config_from_env(env={"FORGE_ML_LEDGER": "sometimes"})


def test_ledger_off_keeps_the_file_layout(tel, tmp_path, ledger_env, fake, monkeypatch):
    monkeypatch.setenv("FORGE_ML_LEDGER", "off")
    run = tel.init(attempt=1, checkpoint_root=_root(tmp_path))
    res = run.checkpoints.save(1, b"x")
    assert res.published and res.fence == "file"
    assert (_root(tmp_path) / "attempt-1" / "step-1" / "manifest.json").exists()
    assert fake.calls == []


# -- the ledger fence ------------------------------------------------------------


def test_ledger_fenced_save_is_isolated_per_incarnation(tel, tmp_path, ledger_env, fake):
    root = _root(tmp_path)
    run = tel.init(attempt=1, checkpoint_root=root)
    store = run.checkpoints
    assert store.ledger_epoch == 1 and len(store.incarnation) == 32
    res = store.save(10, b"hello")
    assert res.published and not res.fenced and res.fence == "ledger"
    d = root / "attempt-1" / ("phase-" + "train".encode().hex()) / f"incarnation-{store.incarnation}" / "step-10"
    assert res.path == d and (d / "manifest.json").exists()
    row = fake.ledger.published[("run-uid", 10)]
    assert row["uri"] == (d / "manifest.json").resolve().as_uri() and row["manifestDigest"] == res.manifest_digest
    assert json.loads((root / "published" / "step-10.json").read_text())["manifest_digest"] == res.manifest_digest
    (span,) = tel.ended("ml.checkpoint.save")
    assert span.attributes["ml.checkpoint.fence"] == "ledger" and span.attributes["ml.attempt.epoch"] == 1
    assert fake.ledger.roots["run-uid"] == root.resolve().as_uri()
    run.close()
    assert fake.ledger.ended[-1]["exitKind"] == "completed"


def test_a_newer_incarnation_of_the_same_attempt_fences_the_older(tel, tmp_path, ledger_env, fake):
    """The file EPOCH cannot tell two incarnations of one attempt apart; the
    ledger's epoch does."""
    root = _root(tmp_path)
    old = tel.init(attempt=1, checkpoint_root=root)
    assert old.checkpoints.save(1, b"one").published
    new = tel.init(attempt=1, checkpoint_root=root)
    assert new.checkpoints.ledger_epoch == 2
    with pytest.raises(train.StaleAttemptError, match="attempt_fenced"):
        old.checkpoints.save(2, b"stale")
    assert not (root / "published" / "step-2.json").exists()
    assert [r["step"] for r in fake.ledger.refused] == [2]
    (span,) = [s for s in tel.ended("ml.checkpoint.save") if s.attributes["ml.checkpoint.step"] == 2]
    assert span.attributes["ml.checkpoint.fenced"] is True and span.attributes["ml.checkpoint.fence"] == "ledger"
    assert new.checkpoints.save(2, b"two").published
    assert new.checkpoints.load() == b"two"


def test_an_attempt_that_begins_after_a_newer_one_is_superseded(tel, tmp_path, ledger_env, fake):
    # Two roots: the old attempt cannot see the new one's EPOCH file (a
    # filesystem without cross-host locks), so only the ledger fences it.
    tel.init(attempt=2, checkpoint_root=tmp_path / "a")
    old = tel.init(attempt=1, checkpoint_root=tmp_path / "b", on_stale="log")
    res = old.checkpoints.save(1, b"late")
    assert res.fenced and not res.published and res.fence == "ledger"
    assert ("run-uid", 1) not in fake.ledger.published


def test_a_lost_response_is_retried_idempotently(tel, tmp_path, ledger_env, fake):
    run = tel.init(attempt=1, checkpoint_root=_root(tmp_path))
    fake.fault = "drop_after_commit"
    res = run.checkpoints.save(3, b"x")
    assert res.published and res.fence == "ledger"
    assert fake.calls.count("PublishMlCheckpoint") == 2 and fake.ledger.refused == []


def test_replacement_group_after_a_partial_save(tel, tmp_path, ledger_env, fake, monkeypatch):
    """A replacement process group with the same attempt number saves step k
    after its predecessor reserved shards and wrote only some of them: the
    prefixes are distinct, no predecessor marker is consumed, the published
    manifest names only the replacement's files, and the predecessor's
    resumed publish is fenced."""
    root = _root(tmp_path)
    monkeypatch.setenv("FORGE_INCARNATION", "a" * 32)
    a0 = tel.init(attempt=1, rank=0, world_size=2, checkpoint_root=root, on_stale="log")
    a1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=root)
    a1.checkpoints.save(7, b"a-rank1")  # rank 1's shard and .done; rank 0 never finishes
    monkeypatch.setenv("FORGE_INCARNATION", "b" * 32)
    b0 = tel.init(attempt=1, rank=0, world_size=2, checkpoint_root=root)
    b1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=root)
    assert b1.checkpoints.save(7, b"b-rank1").published is None
    res = b0.checkpoints.save(7, b"b-rank0")
    assert res.published and res.fence == "ledger"
    a_dir, b_dir = a1.checkpoints.step_dir(7), b0.checkpoints.step_dir(7)
    assert a_dir != b_dir and "incarnation-" + "a" * 32 in str(a_dir) and "incarnation-" + "b" * 32 in str(b_dir)
    manifest = json.loads((b_dir / "manifest.json").read_text())
    assert [s["rank"] for s in manifest["shards"]] == [0, 1]
    assert fake.ledger.published[("run-uid", 7)]["uri"] == (b_dir / "manifest.json").resolve().as_uri()
    assert (a_dir / "shard-1.pt").read_bytes() == b"a-rank1" and not (a_dir / "manifest.json").exists()
    assert b0.checkpoints.load() == b"b-rank0" and b1.checkpoints.load(b0.checkpoints.latest_published()) == b"b-rank1"
    # The predecessor resumes and finishes its save: fenced by the ledger.
    a1.checkpoints.save(8, b"a-rank1")
    late = a0.checkpoints.save(8, b"a-rank0")
    assert late.published is False and late.fenced and late.fence == "ledger"
    assert [r["step"] for r in fake.ledger.refused] == [8]


def test_replacement_isolation_holds_without_the_ledger(tel, tmp_path, ledger_env, monkeypatch):
    ledger_env(url=_closed_port_url(), timeout="0")
    root = _root(tmp_path)
    monkeypatch.setenv("FORGE_INCARNATION", "c" * 32)
    c1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=root)
    c1.checkpoints.save(5, b"c-rank1")
    monkeypatch.setenv("FORGE_INCARNATION", "d" * 32)
    d0 = tel.init(attempt=1, rank=0, world_size=2, checkpoint_root=root)
    d1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=root)
    d1.checkpoints.save(5, b"d-rank1")
    res = d0.checkpoints.save(5, b"d-rank0")
    assert res.published and res.fence == "file"  # no ledger fence is claimed
    assert c1.checkpoints.step_dir(5) != d0.checkpoints.step_dir(5)
    assert d1.checkpoints.load(d0.checkpoints.latest_published()) == b"d-rank1"


def test_ranks_without_a_process_group_need_the_incarnation(tel, tmp_path, ledger_env):
    r1 = tel.init(attempt=1, rank=1, world_size=2, checkpoint_root=_root(tmp_path))
    with pytest.raises(train.CheckpointError, match="FORGE_INCARNATION"):
        r1.checkpoints.save(1, b"x")


# -- degradation -------------------------------------------------------------------


def test_unreachable_ledger_degrades_to_the_file_fence_and_reconciles(tel, tmp_path, ledger_env, fake, caplog):
    root = _root(tmp_path)
    ledger_env(url=_closed_port_url(), timeout="0")
    caplog.set_level(logging.WARNING, logger="reliant_forge.train")
    run = tel.init(attempt=1, checkpoint_root=root)
    store = run.checkpoints
    assert store.ledger_epoch is None
    res = store.save(1, b"one")
    assert res.published and res.fence == "file"
    assert (root / "pending" / "step-1.json").exists()
    assert sum("unreachable" in r.message for r in caplog.records) == 1  # warned once
    (span,) = tel.ended("ml.checkpoint.save")
    assert span.attributes["ml.checkpoint.fence"] == "file"
    # The ledger comes back: the next save begins, reports the claim, and is fenced.
    store._ledger = L.Config("auto", fake.url, store._ledger.token_file, 1.0)
    store._client = L.Client(store._ledger)
    res2 = store.save(2, b"two")
    assert res2.fence == "ledger" and store.ledger_epoch == 1
    assert {s for (_, s) in fake.ledger.published} == {1, 2}
    assert fake.ledger.published[("run-uid", 1)]["fence"] == "ML_CHECKPOINT_FENCE_FILE"
    assert not (root / "pending" / "step-1.json").exists()


def test_first_token_delivery_activates_ledger_without_restarting(tel, tmp_path, ledger_env, fake):
    # The URL and token path exist at startup, but the optional Secret has not
    # been delivered. Keep the same run, client and configuration throughout.
    tok = tmp_path / "ledger-token"
    tok.unlink()
    root = _root(tmp_path)
    run = tel.init(attempt=1, checkpoint_root=root)
    store = run.checkpoints
    assert store.ledger_epoch is None and fake.calls == []
    assert store.save(1, b"before delivery").fence == "file"
    assert (root / "pending" / "step-1.json").exists()

    # Simulate kubelet projecting the first token into the directory mount.
    tok.write_text(TOKEN + "\n")
    saved = store.save(2, b"after delivery")
    assert saved.published and saved.fence == "ledger" and store.ledger_epoch == 1
    assert {s for (_, s) in fake.ledger.published} == {1, 2}
    assert fake.ledger.published[("run-uid", 1)]["fence"] == "ML_CHECKPOINT_FENCE_FILE"
    assert not (root / "pending" / "step-1.json").exists()
    run.close()


def test_a_superseded_attempts_claim_is_orphaned_and_never_resumed(tel, tmp_path, ledger_env, fake):
    root = _root(tmp_path)
    ledger_env(url=_closed_port_url(), timeout="0")
    old = tel.init(attempt=1, checkpoint_root=root)
    assert old.checkpoints.save(30, b"degraded").fence == "file"
    ledger_env()  # back
    new = tel.init(attempt=2, checkpoint_root=root)
    new.checkpoints.save(20, b"fenced")
    # attempt 1's claim reaches the ledger late, through attempt 1 itself.
    old.checkpoints._ledger = L.Config("auto", fake.url, old.checkpoints._ledger.token_file, 1.0)
    old.checkpoints._client = L.Client(old.checkpoints._ledger)
    old.checkpoints._report_pending()
    assert [r["step"] for r in fake.ledger.orphaned] == [30]
    assert not (root / "published" / "step-30.json").exists() and (root / "orphaned" / "step-30.json").exists()
    assert new.checkpoints.latest_published().step == 20


def test_unimplemented_degrades_without_retrying(tel, tmp_path, ledger_env, fake):
    ledger_env(timeout="5")
    fake.fault = "unimplemented"
    start = time.monotonic()
    run = tel.init(attempt=1, checkpoint_root=_root(tmp_path))
    assert run.checkpoints.ledger_epoch is None and fake.calls == ["BeginMlAttempt"]
    assert time.monotonic() - start < 2
    assert run.checkpoints.save(1, b"x").fence == "file"


def test_transient_failures_retry_within_the_budget(tel, tmp_path, ledger_env, fake):
    ledger_env(timeout="1")
    fake.fault = "unavailable"
    start = time.monotonic()
    run = tel.init(attempt=1, checkpoint_root=_root(tmp_path))
    elapsed = time.monotonic() - start
    assert run.checkpoints.ledger_epoch is None
    assert fake.calls.count("BeginMlAttempt") >= 2 and elapsed < 4


def test_required_mode_never_falls_back(tel, tmp_path, ledger_env, monkeypatch):
    ledger_env(url=_closed_port_url(), timeout="0")
    monkeypatch.setenv("FORGE_ML_LEDGER", "required")
    root = _root(tmp_path)
    run = tel.init(attempt=1, checkpoint_root=root, on_stale="log")
    with pytest.raises(train.LedgerUnavailableError):
        run.checkpoints.save(1, b"x")
    assert not (root / "published" / "step-1.json").exists() and not (root / "pending").exists()


def test_rewind_boundary_survives_crash_with_published_ledger_records(tel, tmp_path, ledger_env, fake, monkeypatch):
    a1 = tel.init(attempt=1, checkpoint_root=tmp_path)
    a1.checkpoints.save(100, b"safe")
    a1.checkpoints.save(300, b"discarded")
    monkeypatch.setenv("FORGE_RESUME_FROM", str(tmp_path / "published" / "step-100.json"))
    monkeypatch.setenv("FORGE_RESUME_ATTEMPT", "2")
    a2 = tel.init(attempt=2, checkpoint_root=tmp_path)
    assert a2.checkpoints.load() == b"safe"
    # No replacement save before the crash. The discarded record left
    # published/, and even a stale ledger answer (this fake still hands out
    # step 300) must not resurrect the discarded timeline.
    assert not (tmp_path / "published" / "step-300.json").exists()
    assert (tmp_path / "orphaned" / "step-300.json").exists()
    monkeypatch.delenv("FORGE_RESUME_FROM")
    monkeypatch.delenv("FORGE_RESUME_ATTEMPT")
    a3 = tel.init(attempt=3, checkpoint_root=tmp_path)
    assert a3.checkpoints.load() == b"safe"
    assert [c.step for c in a3.checkpoints.published()] == [100]
    a3.checkpoints.save(250, b"replacement")
    a4 = tel.init(attempt=4, checkpoint_root=tmp_path)
    assert a4.checkpoints.load() == b"replacement"


# -- resume bound to the run's own storage ---------------------------------------


def _resume_from(fake, step, uri, digest):
    fake.ledger.published[("run-uid", step)] = {"step": step, "attempt": 1, "uri": uri, "manifestDigest": digest,
                                                "fence": "ML_CHECKPOINT_FENCE_LEDGER", "epoch": "1",
                                                "incarnation": "x"}


def test_resume_uses_the_ledgers_checkpoint_even_without_a_file_record(tel, tmp_path, ledger_env, fake):
    root = _root(tmp_path)
    a1 = tel.init(attempt=1, checkpoint_root=root)
    a1.checkpoints.save(4, b"four")
    (root / "published" / "step-4.json").unlink()  # the cache was lost (§4.5 case 5)
    a2 = tel.init(attempt=2, checkpoint_root=root)
    assert a2.checkpoints.latest_published().step == 4 and a2.checkpoints.load() == b"four"


@pytest.mark.parametrize("why", ["outside", "digest", "scheme"])
def test_resume_refuses_a_checkpoint_outside_the_runs_storage(tel, tmp_path, ledger_env, fake, caplog, why):
    root = _root(tmp_path)
    a1 = tel.init(attempt=1, checkpoint_root=root)
    a1.checkpoints.save(1, b"mine")
    # A forged publish for a newer step (a stolen token, decision 8).
    evil = tmp_path / "elsewhere"
    evil.mkdir()
    m = evil / "manifest.json"
    m.write_text(json.dumps({"step": 99, "attempt": 1, "shards": [{"rank": 0, "file": "shard-0.pt",
                                                                    "sha256": "0" * 64, "bytes": 1}]}))
    digest = "sha256:" + __import__("hashlib").sha256(m.read_bytes()).hexdigest()
    if why == "outside":
        _resume_from(fake, 99, m.as_uri(), digest)
    elif why == "digest":
        inside = a1.checkpoints.step_dir(1) / "manifest.json"
        _resume_from(fake, 99, inside.resolve().as_uri(), "sha256:" + "f" * 64)
    else:
        _resume_from(fake, 99, "s3://bucket/manifest.json", digest)
    caplog.set_level(logging.WARNING, logger="reliant_forge.train")
    a2 = tel.init(attempt=2, checkpoint_root=root)
    ckpt = a2.checkpoints.latest_published()
    assert ckpt.step == 1 and a2.checkpoints.load() == b"mine"
    assert any("not resuming from checkpoint step 99" in r.message for r in caplog.records)


def test_resume_falls_back_past_a_corrupt_manifest(tel, tmp_path, ledger_env, fake, caplog):
    root = _root(tmp_path)
    a1 = tel.init(attempt=1, checkpoint_root=root)
    a1.checkpoints.save(1, b"old")
    newest = a1.checkpoints.save(2, b"new")
    manifest = newest.path / "manifest.json"
    manifest.write_bytes(manifest.read_bytes() + b"\n")  # valid JSON, wrong digest
    a2 = tel.init(attempt=2, checkpoint_root=root)
    assert a2.checkpoints._ledger_resume.step == 2
    assert a2.checkpoints.latest_published().step == 1
    assert a2.checkpoints.load() == b"old"
    assert any("skipping unreadable publish record" in r.message for r in caplog.records)
    assert any("not resuming from checkpoint step 2" in r.message for r in caplog.records)


@pytest.mark.parametrize("override_kind", ["manifest", "record"])
def test_resume_override_outside_root_is_refused(tel, tmp_path, ledger_env, monkeypatch, override_kind):
    other = tel.init(attempt=1, checkpoint_root=tmp_path / "other")
    saved = other.checkpoints.save(1, b"outside")
    run = tel.init(attempt=2, checkpoint_root=_root(tmp_path))
    path = (saved.path / "manifest.json" if override_kind == "manifest"
            else tmp_path / "other" / "published" / "step-1.json")
    if override_kind == "record":
        record = json.loads(path.read_text())
        record["manifest"] = str(saved.path / "manifest.json")
        path.write_text(json.dumps(record))
    monkeypatch.setenv("FORGE_RESUME_FROM", str(path))
    with pytest.raises(train.CheckpointError, match="manifest lies outside"):
        run.checkpoints.latest_published()
    with pytest.raises(train.CheckpointError, match="manifest lies outside"):
        run.checkpoints.load()


def test_a_rewind_boundary_outside_the_root_is_refused_and_changes_nothing(tel, tmp_path, ledger_env, monkeypatch,
                                                                          caplog):
    """A rewind's FORGE_RESUME_FROM must pass resume's root and integrity
    checks before its boundary is recorded or anything orphaned: one outside
    this run's root is refused, and published/ and rewinds/ stay as they
    were."""
    root = _root(tmp_path)
    a1 = tel.init(attempt=1, checkpoint_root=root)
    for step in (100, 200, 300):
        a1.checkpoints.save(step, f"a1-{step}".encode())
    saved = tel.init(attempt=1, checkpoint_root=tmp_path / "other").checkpoints.save(50, b"outside")
    before = {p.name: p.read_bytes() for p in (root / "published").iterdir()}
    monkeypatch.setenv("FORGE_RESUME_FROM", str(saved.path / "manifest.json"))
    monkeypatch.setenv("FORGE_RESUME_ATTEMPT", "2")
    caplog.set_level(logging.WARNING, logger="reliant_forge.train")
    store = tel.init(attempt=2, checkpoint_root=root).checkpoints
    assert any("refusing the rewind's checkpoint" in r.message and "outside" in r.message for r in caplog.records)
    assert {p.name: p.read_bytes() for p in (root / "published").iterdir()} == before
    assert not (root / "rewinds").exists() and not (root / "orphaned").exists()
    with pytest.raises(train.CheckpointError, match="manifest lies outside"):
        store.latest_published()

def test_explicit_checkpoint_with_shard_outside_root_is_refused(tel, tmp_path, ledger_env):
    run = tel.init(attempt=1, checkpoint_root=_root(tmp_path))
    saved = run.checkpoints.save(1, b"outside")
    outside = tmp_path / "shard.pt"
    (saved.path / "shard-0.pt").rename(outside)
    path = saved.path / "manifest.json"
    manifest = json.loads(path.read_text())
    manifest["shards"][0]["file"] = str(outside)
    path.write_text(json.dumps(manifest))
    ckpt = run.checkpoints._read_manifest(path, None)
    with pytest.raises(train.CheckpointError, match="shard .* lies outside"):
        run.checkpoints.load(ckpt)


def test_explicit_checkpoint_checks_manifest_digest(tel, tmp_path, ledger_env):
    run = tel.init(attempt=1, checkpoint_root=_root(tmp_path))
    saved = run.checkpoints.save(1, b"mine")
    path = saved.path / "manifest.json"
    ckpt = run.checkpoints._read_manifest(path, None)
    path.write_bytes(path.read_bytes() + b"\n")
    with pytest.raises(train.CheckpointError, match="digest .* != published"):
        run.checkpoints.load(ckpt)


def test_resume_falls_back_past_a_corrupt_shard(tel, tmp_path, ledger_env, fake, caplog):
    """Every shard's sha256 is checked before resuming, not only the
    manifest's digest: a damaged newest checkpoint is refused and the newest
    one that passes is used."""
    root = _root(tmp_path)
    a1 = tel.init(attempt=1, checkpoint_root=root)
    a1.checkpoints.save(1, b"old")
    newest = a1.checkpoints.save(2, b"new")
    (newest.path / "shard-0.pt").write_bytes(b"bad")  # the manifest is intact
    caplog.set_level(logging.WARNING, logger="reliant_forge.train")
    a2 = tel.init(attempt=2, checkpoint_root=root)
    assert a2.checkpoints._ledger_resume.step == 2  # the ledger hands out step 2
    ckpt = a2.checkpoints.latest_published()
    assert ckpt.step == 1 and a2.checkpoints.load() == b"old"
    assert sum("does not match its sha256" in r.message for r in caplog.records) == 2  # the ledger's and the record's


@pytest.mark.parametrize("rewound_store_built", [True, False])
def test_a_rewind_discards_later_checkpoints_for_every_later_attempt(tel, tmp_path, ledger_env, fake, monkeypatch,
                                                                       rewound_store_built):
    """ML remediation rewinds attempt 1 from step 300 to step 100 (a loss
    spike at 150). The rewound attempt 2 crashes before it saves anything,
    whether or not it got as far as building its store; attempt 3, the
    rewind's env still mounted, resumes step 100 and never attempt 1's
    discarded step 300, whose record is still on disk."""
    root = _root(tmp_path)
    a1 = tel.init(attempt=1, checkpoint_root=root)
    for step in (100, 200, 300):
        a1.checkpoints.save(step, f"a1-{step}".encode())
    # RewindMlRun: the ledger fences attempt 1 and orphans its steps past 100.
    with fake.ledger.lock:
        for key in [k for k in fake.ledger.published if k[1] > 100]:
            fake.ledger.orphaned.append(fake.ledger.published.pop(key))
        fake.ledger.phase("run-uid")["superseded_below"] = 2
    rec = json.loads((root / "published" / "step-100.json").read_text())
    monkeypatch.setenv("FORGE_RESUME_FROM", str(root / rec["manifest"]))
    monkeypatch.setenv("FORGE_RESUME_ATTEMPT", "2")
    monkeypatch.setenv("FORGE_SKIP_DATA", "100:150")
    if rewound_store_built:
        a2 = tel.init(attempt=2, checkpoint_root=root)
        assert a2.checkpoints.load() == b"a1-100"
    else:
        assert (root / "published" / "step-300.json").exists()
    a3 = tel.init(attempt=3, checkpoint_root=root)
    got = a3.checkpoints.latest_published()
    assert (got.step, got.attempt) == (100, 1) and a3.checkpoints.load() == b"a1-100"
    assert [c.step for c in a3.checkpoints.published()] == [100]
    assert not (root / "published" / "step-300.json").exists()
    # The discarded steps are free again: attempt 3 publishes its own step 200.
    assert a3.checkpoints.save(200, b"a3-200").published
    a4 = tel.init(attempt=4, checkpoint_root=root)
    got = a4.checkpoints.latest_published()
    assert (got.step, got.attempt) == (200, 3) and a4.checkpoints.load() == b"a3-200"


def test_the_ledger_refuses_a_publish_outside_the_declared_root(tmp_path, fake):
    tok = tmp_path / "t"
    tok.write_text(TOKEN)
    client = L.Client(L.Config("auto", fake.url, str(tok), 1.0))
    root = (tmp_path / "ckpt").as_uri()
    client.begin(run_id="r", phase_key="train", attempt=1, incarnation="e" * 32, world_size=1, holder="h",
                 project="", checkpoint_root=root)
    for uri in ((tmp_path / "elsewhere" / "manifest.json").as_uri(), root + "/../elsewhere/manifest.json",
                root + "-sibling/manifest.json"):
        with pytest.raises(L.LedgerRefused) as e:
            client.publish(run_id="r", phase_key="train", step=1, attempt=1, epoch=1, incarnation="e" * 32,
                           manifest_digest="sha256:" + "0" * 64, uri=uri, nbytes=1, world_size=1,
                           fence=L.FENCE_LEDGER)
        assert e.value.reason == L.REASON_URI_OUTSIDE_ROOT
    client.publish(run_id="r", phase_key="train", step=1, attempt=1, epoch=1, incarnation="e" * 32,
                   manifest_digest="sha256:" + "0" * 64, uri=root + "/attempt-1/manifest.json", nbytes=1,
                   world_size=1, fence=L.FENCE_LEDGER)


def test_checkpoint_dir_outside_the_root_is_refused_with_a_ledger(tel, tmp_path, ledger_env, monkeypatch):
    monkeypatch.setenv("FORGE_CHECKPOINT_DIR", str(tmp_path / "elsewhere"))
    with pytest.raises(ValueError, match="outside the checkpoint root"):
        tel.init(attempt=1, checkpoint_root=_root(tmp_path))


# -- a real stale process: SIGSTOP, a newer attempt, SIGCONT ---------------------

_WORKER = textwrap.dedent('''
    import sys, time
    from reliant_forge import train
    run = train.init(run_id="run-uid", attempt=int(sys.argv[1]), configure=False, on_stale="raise")
    store = run.checkpoints
    print("epoch", store.ledger_epoch, flush=True)
    store.save(int(sys.argv[2]), b"first")
    print("saved", flush=True)
    sys.stdin.readline()  # the test stops and resumes this process around here
    try:
        store.save(int(sys.argv[3]), b"after-wake")
        print("published", flush=True)
    except train.StaleAttemptError as e:
        print("fenced", e, flush=True)
''')


@pytest.mark.skipif(not hasattr(signal, "SIGSTOP"), reason="needs POSIX signals")
def test_a_stopped_stale_attempt_is_fenced_when_it_wakes(tmp_path, ledger_env, fake):
    """The stand-in for the k3d e2e (rollout slice 6) at process level."""
    root = _root(tmp_path)
    env = {**os.environ, "FORGE_CHECKPOINT_ROOT": str(root)}
    env.pop("FORGE_INCARNATION", None)

    def start(attempt, first, second):
        return subprocess.Popen([sys.executable, "-c", _WORKER, str(attempt), str(first), str(second)],
                                env=env, stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)

    zombie = start(1, 10, 30)
    try:
        assert zombie.stdout.readline().split() == ["epoch", "1"]
        assert zombie.stdout.readline().strip() == "saved"
        zombie.send_signal(signal.SIGSTOP)
        # A replacement incarnation of the SAME attempt: the file EPOCH cannot
        # tell them apart, so only the ledger can fence the stopped one.
        fresh = start(1, 20, 21)
        assert fresh.stdout.readline().split() == ["epoch", "2"]
        assert fresh.stdout.readline().strip() == "saved"
        fresh.communicate("\n", timeout=30)
        zombie.send_signal(signal.SIGCONT)
        out, _ = zombie.communicate("\n", timeout=30)
    finally:
        for p in (zombie,):
            if p.poll() is None:
                p.kill()
    assert out.startswith("fenced") and "attempt_fenced" in out, out
    assert {s for (_, s) in fake.ledger.published} == {10, 20, 21}
    assert [r["step"] for r in fake.ledger.refused] == [30]
    assert not (root / "published" / "step-30.json").exists()
