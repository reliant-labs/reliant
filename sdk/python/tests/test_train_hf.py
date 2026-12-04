"""ReliantCallback driven the way transformers.Trainer drives it. Skipped
without transformers."""

from __future__ import annotations

from types import SimpleNamespace

import pytest

pytest.importorskip("transformers")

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
