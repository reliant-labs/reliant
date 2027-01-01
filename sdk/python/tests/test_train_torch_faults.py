"""A straggler and a hang in a two-process gloo DDP world, seen through
reliant_forge.train's per-rank telemetry: what the control plane's
straggler-rank and hang-detected rules read. Skipped without torch.

Rank 1 is artificially slowed (a sleep in its forward): DDP's gradient
all-reduce makes rank 0 wait for it inside backward, so both ranks' whole-step
times match and only the exposed communication ``time_ddp_comm`` measures
tells the straggler apart. Then rank 0 stops heartbeating (its loop sleeps
mid-step, outside any SDK call) and rank 1, once its forward is done, blocks
in the all-reduce: both ranks keep being reported, and rank 0's heartbeat is
the older.
"""

from __future__ import annotations

import json
import os
import socket
import threading
import time

import pytest

torch = pytest.importorskip("torch")
dist = pytest.importorskip("torch.distributed")

SLOW = 0.15  # rank 1's extra forward time per step
HANG = 1.5  # how long rank 0's loop stops
WARMUP, MEASURED = 2, 8


def _free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def _rank_times(tel):
    """Cumulative ml.train.rank.step.duration (count, sum) by phase."""
    return {p.attributes.get("ml.step.phase"): (p.count, p.sum) for p in tel.points("ml.train.rank.step.duration")}


def _worker(rank: int, world: int, port: int, out: str) -> None:
    os.environ.update(
        {"MASTER_ADDR": "127.0.0.1", "MASTER_PORT": str(port), "RANK": str(rank), "WORLD_SIZE": str(world),
         "FORGE_RUN": "gloo-faults", "FORGE_RESTART_ATTEMPT": "0"}
    )
    from torch.nn.parallel import DistributedDataParallel as DDP

    from reliant_forge.train import torch as rt

    from .train_helpers import Telemetry

    tel = Telemetry()
    run = tel.init(run_id=None)
    run.init_process_group(backend="gloo")
    torch.manual_seed(0)
    model = DDP(torch.nn.Linear(8, 1))
    rt.time_ddp_comm(run, model)
    opt = torch.optim.SGD(model.parameters(), lr=0.01)
    x, y = torch.randn(4, 8), torch.randn(4, 1)

    def step(n: int, slow: float = 0.0, stall: float = 0.0) -> None:
        with run.step(n):
            if stall:
                time.sleep(stall)  # the loop is stuck: no SDK call, no beat
            with run.phase("forward"):
                if slow:
                    time.sleep(slow)
                loss = torch.nn.functional.mse_loss(model(x), y)
            with run.phase("backward"):
                opt.zero_grad()
                loss.backward()  # DDP's all-reduce: the faster rank waits here
            with run.phase("optimizer"):
                opt.step()

    # 1. The straggler. Warm-up steps first: DDP rebuilds its buckets in the
    # second forward, a collective outside backward.
    for n in range(WARMUP):
        step(n)
    before = _rank_times(tel)
    for n in range(WARMUP, WARMUP + MEASURED):
        step(n, slow=SLOW if rank == 1 else 0.0)
    after = _rank_times(tel)

    def delta(phase):
        c0, s0 = before.get(phase, (0, 0.0))
        c1, s1 = after.get(phase, (0, 0.0))
        return c1 - c0, s1 - s0

    steps, whole = delta(None)
    comm_steps, comm = delta("comm_exposed")

    # 2. The hang: sample the reported heartbeat from a thread, as the
    # metric reader's export thread observes it, while rank 0's loop stalls.
    samples = []
    stop = threading.Event()

    def sample() -> None:
        while not stop.is_set():
            for p in tel.points("ml.train.heartbeat"):
                samples.append((time.time(), p.value))
            time.sleep(0.05)

    sampler = threading.Thread(target=sample, daemon=True)
    sampler.start()
    time.sleep(0.2)
    hang_start = time.time()
    # Rank 1 computes its forward (0.1 s) and then waits in the all-reduce, so
    # its last beat is clearly after rank 0's, whose loop stopped first.
    step(WARMUP + MEASURED, stall=HANG if rank == 0 else 0.0, slow=0.1 if rank == 1 else 0.0)
    hang_end = time.time()
    time.sleep(0.2)
    stop.set()
    sampler.join()

    with open(os.path.join(out, f"rank-{rank}.json"), "w") as f:
        json.dump({"steps": steps, "whole": whole, "comm_steps": comm_steps, "comm": comm,
                   "samples": samples, "hang_start": hang_start, "hang_end": hang_end}, f)
    dist.destroy_process_group()
    run.close()


def _frozen(samples, start, end):
    """The beat value reported throughout [start, end], and how many reports
    carried it; None when it moved."""
    inside = [v for t, v in samples if start <= t <= end]
    if not inside or len(set(inside)) != 1:
        return None, len(inside)
    return inside[0], len(inside)


def test_two_process_gloo_straggler_and_hang(tmp_path):
    import torch.multiprocessing as mp

    out = tmp_path / "out"
    out.mkdir()
    mp.spawn(_worker, args=(2, _free_port(), str(out)), nprocs=2, join=True)
    r0, r1 = (json.loads((out / f"rank-{r}.json").read_text()) for r in (0, 1))

    # The straggler: equal whole steps, but rank 0 spends rank 1's extra time
    # waiting in the all-reduce, so rank 1's own time (whole less exposed
    # communication) is the long one.
    for r in (r0, r1):
        assert r["steps"] == r["comm_steps"] == MEASURED, r
    whole0, whole1 = r0["whole"] / MEASURED, r1["whole"] / MEASURED
    assert whole0 >= SLOW * 0.8 and whole1 >= SLOW * 0.8
    assert abs(whole0 - whole1) <= 0.3 * max(whole0, whole1), (whole0, whole1)
    own0 = (r0["whole"] - r0["comm"]) / MEASURED
    own1 = (r1["whole"] - r1["comm"]) / MEASURED
    assert r0["comm"] / MEASURED >= SLOW * 0.6, r0
    assert own1 >= SLOW * 0.8, own1
    assert own1 >= 3 * own0, (own0, own1)

    # The hang: through the middle of the stall both ranks keep being reported
    # (the export thread runs; the loop does not) with a beat that no longer
    # moves, and rank 0, whose loop stopped, has the older one.
    start, end = r0["hang_start"] + 0.3, r0["hang_start"] + HANG - 0.2
    beat0, n0 = _frozen(r0["samples"], start, end)
    beat1, n1 = _frozen(r1["samples"], start, end)
    assert beat0 is not None and beat1 is not None, (r0["samples"], r1["samples"])
    assert n0 >= 5 and n1 >= 5
    assert beat0 <= r0["hang_start"] + 0.05
    assert beat1 - beat0 >= 0.05, (beat0, beat1)
    # After the stall both beat again.
    assert max(v for _, v in r0["samples"]) > beat0 and max(v for _, v in r1["samples"]) > beat1


def _subgroup_worker(rank: int, world: int, port: int, out: str) -> None:
    os.environ.update(
        {"MASTER_ADDR": "127.0.0.1", "MASTER_PORT": str(port), "RANK": str(rank), "WORLD_SIZE": str(world),
         "FORGE_RUN": "gloo-subgroups", "FORGE_RESTART_ATTEMPT": "0"}
    )
    from torch.nn.parallel import DistributedDataParallel as DDP

    from reliant_forge.train import torch as rt

    from .train_helpers import Telemetry

    tel = Telemetry()
    run = tel.init(run_id=None)
    run.init_process_group(backend="gloo")
    # Two data-parallel groups, {0, 1} and {2, 3}: every rank creates both.
    groups = [dist.new_group([0, 1]), dist.new_group([2, 3])]
    model = DDP(torch.nn.Linear(1, 1, bias=False), process_group=groups[rank // 2])
    rt.time_ddp_comm(run, model)
    with run.step(0):
        # d(w*x)/dw = x = rank + 1: the reduced gradient is the mean of x
        # over the rank's own group only.
        model(torch.tensor([[float(rank + 1)]])).sum().backward()
    with open(os.path.join(out, f"rank-{rank}.json"), "w") as f:
        json.dump({"grad": model.module.weight.grad.item()}, f)
    dist.destroy_process_group()
    run.close()


def test_time_ddp_comm_reduces_over_the_models_subgroup(tmp_path):
    """Timing a DDP built over a subgroup keeps its gradients reduced over
    that subgroup, not the world: {0, 1} averages 1 and 2, {2, 3} 3 and 4."""
    import torch.multiprocessing as mp

    out = tmp_path / "out"
    out.mkdir()
    mp.spawn(_subgroup_worker, args=(4, _free_port(), str(out)), nprocs=4, join=True)
    grads = [json.loads((out / f"rank-{r}.json").read_text())["grad"] for r in range(4)]
    assert grads == pytest.approx([1.5, 1.5, 3.5, 3.5]), grads
