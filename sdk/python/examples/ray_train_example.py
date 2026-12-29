"""A tiny CPU Ray Train run reported through reliant_forge.train.ray.

Two Ray Train workers fit y = 3x + 1 by gradient descent in plain Python (no
torch), log the loss every step and report one checkpoint to Ray at
CKPT_STEP. Each worker reports its steps, loss and the checkpoint to forge with
the run id ``ray:<K8S_NAMESPACE>/<FORGE_RAY_CLUSTER>`` (``FORGE_RUN`` when set),
as forge's ``deploy/ray`` template sets the env on every Ray node.

Run it as a RayJob entrypoint (``python ray_train_example.py``) or on a laptop,
where ``ray.init()`` starts a local Ray. Env (all optional):

    TOTAL_STEPS          steps to train (default 20)
    CKPT_STEP            the step whose checkpoint rank 0 reports (default 10)
    NUM_WORKERS          Ray Train workers, one CPU each (default 2)
    STEP_SLEEP_SECONDS   extra sleep per step, to stretch the run (default 0.1)
    RAY_STORAGE_PATH     Ray Train's storage_path (default /tmp/ray-results; a
                         shared path or bucket for a checkpoint every node reads)
    FORGE_RAY_CLUSTER, K8S_NAMESPACE, FORGE_RUN, OTEL_*   as the template sets
"""

from __future__ import annotations

import json
import os
import tempfile
import time

import ray
import ray.train
from ray.train import RunConfig, ScalingConfig

from reliant_forge.train import ray as forge_ray


def _env_int(name: str, default: int) -> int:
    return int(os.environ.get(name) or default)


def train_loop_per_worker(config: dict) -> None:
    run = forge_ray.init(total_steps=config["steps"], params={"lr": config["lr"], "example": "ray_train_example"})
    ctx = ray.train.get_context()
    w, b = 0.0, 0.0
    xs = [(i + ctx.get_world_rank()) / 10.0 for i in range(32)]  # this worker's shard
    for step in run.steps(1, config["steps"] + 1):
        with run.phase("forward"):
            preds = [w * x + b for x in xs]
            loss = sum((p - (3 * x + 1)) ** 2 for p, x in zip(preds, xs)) / len(xs)
        with run.phase("optimizer"):
            gw = sum(2 * (p - (3 * x + 1)) * x for p, x in zip(preds, xs)) / len(xs)
            gb = sum(2 * (p - (3 * x + 1)) for p, x in zip(preds, xs)) / len(xs)
            w, b = w - config["lr"] * gw, b - config["lr"] * gb
        run.add_samples(len(xs))
        run.log(step, loss=loss, w=w, b=b)
        if step == config["ckpt_step"]:
            # Every worker calls report (Ray's barrier); rank 0 alone saves.
            with tempfile.TemporaryDirectory() as d:
                ckpt = None
                if ctx.get_world_rank() == 0:
                    with open(os.path.join(d, "model.json"), "w") as f:
                        json.dump({"w": w, "b": b, "step": step}, f)
                    ckpt = ray.train.Checkpoint.from_directory(d)
                forge_ray.report({"loss": loss, "step": step}, checkpoint=ckpt)
        time.sleep(config["sleep"])
    run.close()


def main() -> None:
    steps = _env_int("TOTAL_STEPS", 20)
    ray.init()
    trainer_cls = _trainer()
    result = trainer_cls(
        train_loop_per_worker,
        train_loop_config={
            "steps": steps,
            "ckpt_step": min(_env_int("CKPT_STEP", 10), steps),
            "lr": 0.05,
            "sleep": float(os.environ.get("STEP_SLEEP_SECONDS") or 0.1),
        },
        scaling_config=ScalingConfig(num_workers=_env_int("NUM_WORKERS", 2), use_gpu=False, resources_per_worker={"CPU": 1}),
        run_config=RunConfig(name="forge-ray-example", storage_path=os.environ.get("RAY_STORAGE_PATH") or "/tmp/ray-results"),
    ).fit()
    print(f"ray_train_example: done; checkpoint {result.checkpoint}")


def _trainer():
    """Ray Train V2's DataParallelTrainer (the default from Ray 2.5x), else V1's."""
    try:
        from ray.train.v2._internal.constants import is_v2_enabled
    except ImportError:
        is_v2_enabled = lambda: False  # noqa: E731
    if is_v2_enabled():
        from ray.train.v2.api.data_parallel_trainer import DataParallelTrainer
    else:
        from ray.train.data_parallel_trainer import DataParallelTrainer
    return DataParallelTrainer


if __name__ == "__main__":
    main()
