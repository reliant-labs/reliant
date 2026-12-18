"""A tiny CPU DDP (gloo) training run reported through reliant_forge.train.

A small MLP regresses a fixed random linear map on synthetic data. It resumes
from the newest published checkpoint, times each step by phase, logs
loss / grad_norm / lr / tokens_per_second, and saves a fenced checkpoint every
CKPT_EVERY steps.

Env (all optional):

    TOTAL_STEPS           steps to train (default 600)
    CKPT_EVERY            checkpoint every N steps (default 50)
    STEP_SLEEP_SECONDS    extra sleep per step, to stretch the run (default 0.25:
                          600 steps take about 2.5 minutes)
    BATCH_SIZE            samples per rank per step (default 32)
    TIME_DDP_COMM         1 (default) times DDP's exposed gradient all-reduce as
                          the comm_exposed phase (train.torch.time_ddp_comm); 0 off
    STRAGGLE_RANK         a rank to slow down, for straggler drills (default: none)
    STRAGGLE_SECONDS      the extra forward time per step of STRAGGLE_RANK (default 0)
    FORGE_CHECKPOINT_ROOT the shared checkpoint store (default /tmp/forge-ckpt)
    FORGE_RUN, FORGE_RESTART_ATTEMPT / FORGE_ATTEMPT, RANK, WORLD_SIZE,
    MASTER_ADDR, MASTER_PORT, OTEL_*   as set by torchrun / the training template

Run it with ``torchrun --nproc-per-node 2 train_gloo.py`` or, as one process,
``python train_gloo.py`` (WORLD_SIZE defaults to 1).
"""

from __future__ import annotations

import os
import time

import torch
import torch.distributed as dist
from torch.nn.parallel import DistributedDataParallel as DDP

from reliant_forge import train
from reliant_forge.train import torch as rt


def _env_int(name: str, default: int) -> int:
    return int(os.environ.get(name) or default)


def main() -> None:
    total = _env_int("TOTAL_STEPS", 600)
    every = _env_int("CKPT_EVERY", 50)
    sleep = float(os.environ.get("STEP_SLEEP_SECONDS") or 0.25)
    batch = _env_int("BATCH_SIZE", 32)
    straggler = int(os.environ.get("STRAGGLE_RANK") or -1)
    straggle = float(os.environ.get("STRAGGLE_SECONDS") or 0)
    os.environ.setdefault("FORGE_CHECKPOINT_ROOT", "/tmp/forge-ckpt")
    os.environ.setdefault("RANK", "0")
    os.environ.setdefault("WORLD_SIZE", "1")
    os.environ.setdefault("MASTER_ADDR", "127.0.0.1")
    os.environ.setdefault("MASTER_PORT", "29500")

    run = train.init(total_steps=total, params={"total_steps": total, "ckpt_every": every, "batch_size": batch})
    run.init_process_group(backend="gloo")
    rank, world = run.identity.rank, run.identity.world_size

    torch.manual_seed(0)
    model = DDP(torch.nn.Sequential(torch.nn.Linear(16, 64), torch.nn.ReLU(), torch.nn.Linear(64, 1)))
    if os.environ.get("TIME_DDP_COMM", "1") != "0":
        rt.time_ddp_comm(run, model)  # comm_exposed per step: the straggler rule's input
    opt = torch.optim.SGD(model.parameters(), lr=0.02)
    sched = torch.optim.lr_scheduler.CosineAnnealingLR(opt, T_max=max(total, 1))
    target = 0.25 * torch.randn(16, 1, generator=torch.Generator().manual_seed(1))

    start = 0
    ckpt = run.checkpoints.latest_published()  # only published (complete, unfenced) checkpoints
    if ckpt is not None:
        state = run.checkpoints.load(ckpt)  # span ml.checkpoint.load
        rt.restore(state, model, opt)
        sched.load_state_dict(state["sched"])
        start = ckpt.step + 1
        if rank == 0:
            print(f"attempt {run.identity.attempt}: resumed at step {start}", flush=True)

    gen = torch.Generator().manual_seed(1000 + rank)
    for step in run.steps(start, total):
        t0 = time.perf_counter()
        with run.phase("data_wait"):
            x = torch.randn(batch, 16, generator=gen)
            y = x @ target
        with run.phase("forward"):
            if rank == straggler and straggle:
                time.sleep(straggle)  # a slow GPU: the other ranks wait for it in backward
            loss = torch.nn.functional.mse_loss(model(x), y)
        with run.phase("backward"):
            opt.zero_grad()
            loss.backward()
        with run.phase("optimizer"):
            grad_norm = torch.nn.utils.clip_grad_norm_(model.parameters(), 1.0)
            opt.step()
            sched.step()
        if sleep:
            with run.phase("other"):
                time.sleep(sleep)
        tokens = batch * 16 * world
        run.add_samples(batch)
        run.add_tokens(batch * 16)
        run.log(
            step,
            {"train/loss": loss.item(), "grad_norm": float(grad_norm), "lr": sched.get_last_lr()[0],
             "tokens_per_second": tokens / (time.perf_counter() - t0)},
        )
        if (step + 1) % every == 0 or step + 1 == total:
            with run.phase("checkpoint"):
                run.checkpoints.save(step, rt.state(model, opt, step=step, sched=sched.state_dict()))
            if rank == 0:
                print(f"step {step}: loss {loss.item():.4f}, checkpoint published", flush=True)

    dist.destroy_process_group()
    if rank == 0:
        print(f"done: {total} steps, local goodput {run.goodput():.2f}", flush=True)
    run.close()


if __name__ == "__main__":
    main()
