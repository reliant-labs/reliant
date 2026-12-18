"""reliant_forge.train with torch: a two-process gloo world saving one fenced,
sharded checkpoint, and the torch state helpers. Skipped without torch."""

from __future__ import annotations

import json
import os
import socket

import pytest

torch = pytest.importorskip("torch")
dist = pytest.importorskip("torch.distributed")


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _worker(rank: int, world: int, port: int, root: str, out: str) -> None:
    os.environ.update(
        {"MASTER_ADDR": "127.0.0.1", "MASTER_PORT": str(port), "RANK": str(rank), "WORLD_SIZE": str(world),
         "FORGE_RUN": "gloo-run", "FORGE_RESTART_ATTEMPT": "0"}
    )
    from reliant_forge import train
    from reliant_forge.train import torch as rt

    from .train_helpers import Telemetry

    tel = Telemetry()
    run = tel.init(run_id=None, checkpoint_root=root)
    run.init_process_group(backend="gloo")
    model = torch.nn.Linear(2, 1)
    with run.step(1):
        t = torch.ones(1) * (rank + 1)
        dist.all_reduce(t)
    res = run.checkpoints.save(1, rt.state(model, step=1))
    model2 = torch.nn.Linear(2, 1)
    start = rt.resume(run, model2)
    assert torch.equal(model.weight, model2.weight)
    (init_span,) = tel.ended("ml.attempt.init")
    with open(os.path.join(out, f"rank-{rank}.json"), "w") as f:
        json.dump({"published": res.published, "start": start, "sum": t.item(),
                   "backend": init_span.attributes["ml.attempt.init.backend"],
                   "rank_attr": init_span.attributes["ml.rank"]}, f)
    dist.destroy_process_group()
    del train


def test_two_process_gloo_checkpoint(tmp_path):
    import torch.multiprocessing as mp

    root, out = tmp_path / "ckpt", tmp_path / "out"
    out.mkdir()
    mp.spawn(_worker, args=(2, _free_port(), str(root), str(out)), nprocs=2, join=True)
    r0 = json.loads((out / "rank-0.json").read_text())
    r1 = json.loads((out / "rank-1.json").read_text())
    assert r0["published"] is True and r1["published"] is True  # rank 0 broadcasts the outcome
    assert r0["start"] == r1["start"] == 2
    assert r0["sum"] == r1["sum"] == 3.0
    assert r0["backend"] == "gloo" and r1["rank_attr"] == 1
    manifest = json.loads((root / "attempt-1" / "step-1" / "manifest.json").read_text())
    assert [s["rank"] for s in manifest["shards"]] == [0, 1]
    assert all(s["format"] == "torch" for s in manifest["shards"])


def _reservation_worker(rank: int, port: int, root: str, on_stale: str) -> None:
    from datetime import timedelta

    from reliant_forge.train import StaleAttemptError

    from .train_helpers import Telemetry

    os.environ.update(
        {"MASTER_ADDR": "127.0.0.1", "MASTER_PORT": str(port), "RANK": str(rank), "WORLD_SIZE": "2",
         "FORGE_RUN": "gloo-reservation", "FORGE_RESTART_ATTEMPT": "0"}
    )
    tel = Telemetry()
    run = tel.init(run_id=None, checkpoint_root=root, on_stale=on_stale)
    run.init_process_group(backend="gloo", timeout=timedelta(seconds=10))
    try:
        def writer(f):
            pytest.fail("a collectively rejected save must not serialize any shard")

        if on_stale == "raise":
            with pytest.raises(StaleAttemptError, match="already saved or reserved for rank 0"):
                run.checkpoints.save(1, writer)
        else:
            result = run.checkpoints.save(1, writer)
            assert result.published is False
            assert result.fenced is True
            assert result.bytes == 0
        (span,) = tel.ended("ml.checkpoint.save")
        assert span.attributes["ml.checkpoint.published"] is False
        assert span.attributes["ml.checkpoint.fenced"] is True
        # Both ranks returned from save and can still use the process group.
        dist.barrier()
    finally:
        dist.destroy_process_group()


@pytest.mark.parametrize("on_stale", ["raise", "log"])
def test_two_process_gloo_partial_reservation(tmp_path, on_stale):
    import torch.multiprocessing as mp

    root = tmp_path / "ckpt"
    step = root / "attempt-1" / "step-1"
    step.mkdir(parents=True)
    # An interrupted save left only rank 0's reservation, with no shards.
    reservation = step / "shard-0.reserved"
    reservation.touch()
    mp.spawn(_reservation_worker, args=(_free_port(), str(root), on_stale), nprocs=2, join=True)
    assert reservation.exists()
    assert not list(step.glob("*.pt"))
    assert not list(step.glob("*.done"))
    assert not (step / "manifest.json").exists()
    assert not list((root / "published").iterdir())


def _ledger_worker(rank: int, port: int, root: str, out: str) -> None:
    os.environ.update(
        {"MASTER_ADDR": "127.0.0.1", "MASTER_PORT": str(port), "RANK": str(rank), "WORLD_SIZE": "2",
         "FORGE_RUN": "gloo-ledger", "FORGE_RESTART_ATTEMPT": "0"}
    )
    from reliant_forge.train import torch as rt

    from .train_helpers import Telemetry

    tel = Telemetry()
    run = tel.init(run_id=None, checkpoint_root=root)
    run.init_process_group(backend="gloo")
    model = torch.nn.Linear(2, 1)
    res = run.checkpoints.save(1, rt.state(model, step=1))
    run.close()
    dist.barrier()
    if rank == 0:
        os.unlink(os.path.join(root, "published", "step-1.json"))
    dist.barrier()
    run = tel.init(run_id=None, checkpoint_root=root)  # only rank 0 has the ledger resume point
    model2 = torch.nn.Linear(2, 1)
    start = rt.resume(run, model2)  # every rank resumes from rank 0's choice
    assert torch.equal(model.weight, model2.weight)
    with open(os.path.join(out, f"rank-{rank}.json"), "w") as f:
        json.dump({"published": res.published, "fence": res.fence, "dir": str(res.path), "start": start,
                   "epoch": run.checkpoints.ledger_epoch}, f)
    run.close()
    dist.destroy_process_group()


def test_two_process_gloo_checkpoint_with_a_ledger(tmp_path, monkeypatch):
    """Rank 0 alone begins and publishes; every rank takes its incarnation
    (one storage prefix) and its resume choice over the process group."""
    import torch.multiprocessing as mp

    from .ledger_fake import TOKEN, FakeLedger

    fake = FakeLedger()
    try:
        tok = tmp_path / "token"
        tok.write_text(TOKEN)
        monkeypatch.setenv("FORGE_ML_LEDGER_URL", fake.url)
        monkeypatch.setenv("FORGE_ML_LEDGER_TOKEN_FILE", str(tok))
        monkeypatch.delenv("FORGE_INCARNATION", raising=False)
        root, out = tmp_path / "ckpt", tmp_path / "out"
        out.mkdir()
        mp.spawn(_ledger_worker, args=(_free_port(), str(root), str(out)), nprocs=2, join=True)
        r0 = json.loads((out / "rank-0.json").read_text())
        r1 = json.loads((out / "rank-1.json").read_text())
        assert r0["published"] is True and r1["published"] is True
        assert r0["fence"] == r1["fence"] == "ledger"
        assert r0["dir"] == r1["dir"] and "/incarnation-" in r0["dir"]
        assert r0["start"] == r1["start"] == 2
        assert r0["epoch"] == 2 and r1["epoch"] is None  # only rank 0 talks to the ledger
        assert fake.calls.count("BeginMlAttempt") == 2 and fake.calls.count("EndMlAttempt") == 2
        assert {s for (_, s) in fake.ledger.published} == {1}
    finally:
        fake.close()
