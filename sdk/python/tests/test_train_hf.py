"""ReliantCallback driven the way transformers.Trainer drives it. Skipped
without transformers."""

from __future__ import annotations

import time
from types import SimpleNamespace

import pytest

pytest.importorskip("transformers")
torch = pytest.importorskip("torch")

from reliant_forge.train.hf import ReliantCallback  # noqa: E402

from .train_helpers import Telemetry  # noqa: E402


def test_callback_maps_trainer_events(tmp_path):
    tel = Telemetry()
    cb = ReliantCallback(tel.init())
    args = SimpleNamespace(output_dir=str(tmp_path))
    state = SimpleNamespace(global_step=0, max_steps=2)
    cb.on_train_begin(args, state, None)
    for _ in range(2):
        cb.on_step_begin(args, state, None)
        state.global_step += 1
        cb.on_step_end(args, state, None)
    cb.on_log(args, state, None, logs={"loss": 0.5, "grad_norm": 1.0, "learning_rate": 1e-4, "epoch": 0.1})
    (tmp_path / "checkpoint-2").mkdir()
    (tmp_path / "checkpoint-2" / "model.safetensors").write_bytes(b"x" * 10)
    cb.on_save(args, state, None)
    cb.on_train_end(args, state, None)

    (rec,) = tel.log_records()
    assert rec.attributes["ml.train.step"] == 2 and dict(rec.body)["loss"] == 0.5
    assert [p.value for p in tel.points("ml.train.step")] == [2]
    (save,) = tel.ended("ml.checkpoint.save")
    assert save.attributes["ml.checkpoint.bytes"] == 10 and save.attributes["ml.checkpoint.fenced"] is False
    assert [s.attributes["ml.train.step"] for s in tel.ended("ml.train.step")] == [1]
    # Each step's batch fetch, from train begin and from the step before it.
    (wait,) = [p for p in tel.points("ml.train.rank.step.duration") if p.attributes.get("ml.step.phase") == "data_wait"]
    assert wait.count == 2 and wait.attributes["ml.rank"] == 0
    assert tel.points("ml.train.heartbeat")


def test_evaluation_and_saving_are_not_data_wait(tmp_path):
    tel = Telemetry()
    cb = ReliantCallback(tel.init())
    args = SimpleNamespace(output_dir=str(tmp_path))
    state = SimpleNamespace(global_step=0, max_steps=2)
    cb.on_train_begin(args, state, None)
    cb.on_step_begin(args, state, None)
    state.global_step += 1
    cb.on_step_end(args, state, None)
    before = tel.points("ml.train.heartbeat")[0].value
    time.sleep(0.2)  # an evaluation
    cb.on_prediction_step(args, state, None)
    cb.on_evaluate(args, state, None)
    assert tel.points("ml.train.heartbeat")[0].value > before
    cb.on_step_begin(args, state, None)
    (wait,) = [p for p in tel.points("ml.train.rank.step.duration") if p.attributes.get("ml.step.phase") == "data_wait"]
    assert wait.count == 2 and wait.sum < 0.1


class _Regressor(torch.nn.Module):
    """A tiny model the Trainer can drive: no config, no hub download."""

    def __init__(self) -> None:
        super().__init__()
        self.layer = torch.nn.Linear(4, 1)

    def forward(self, x, labels=None):
        out = self.layer(x)
        return {"loss": torch.nn.functional.mse_loss(out, labels), "logits": out}


def test_callback_under_a_real_trainer(tmp_path):
    pytest.importorskip("accelerate")
    from transformers import Trainer, TrainingArguments

    x = torch.randn(8, 4, generator=torch.Generator().manual_seed(0))
    data = [{"x": row, "labels": row.sum(0, keepdim=True)} for row in x]
    args = TrainingArguments(
        output_dir=str(tmp_path), max_steps=4, per_device_train_batch_size=2, logging_steps=1,
        save_steps=2, report_to=[], use_cpu=True, disable_tqdm=True,
    )
    tel = Telemetry()
    Trainer(model=_Regressor(), args=args, train_dataset=data, callbacks=[ReliantCallback(tel.init(step_span_every=1))]).train()

    assert [s.attributes["ml.train.step"] for s in tel.ended("ml.train.step")] == [1, 2, 3, 4]
    assert [p.value for p in tel.points("ml.train.steps.total")] == [4]
    steps = [r for r in tel.log_records() if "loss" in dict(r.body)]
    assert [r.attributes["ml.train.step"] for r in steps] == [1, 2, 3, 4]
    assert all({"grad_norm", "learning_rate"} <= set(dict(r.body)) for r in steps)
    saves = tel.ended("ml.checkpoint.save")
    assert [s.attributes["ml.checkpoint.step"] for s in saves] == [2, 4]
    assert all(s.attributes["ml.checkpoint.bytes"] > 0 for s in saves)
    (wait,) = [p for p in tel.points("ml.train.rank.step.duration") if p.attributes.get("ml.step.phase") == "data_wait"]
    assert wait.count == 4
