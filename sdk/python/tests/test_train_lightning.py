"""ReliantCallback under a real Lightning Trainer: a tiny CPU model, no
downloads. Skipped without lightning (``pip install 'reliant-forge[lightning]'``)."""

from __future__ import annotations

import json
import os
import time
import warnings

import pytest

torch = pytest.importorskip("torch")
L = pytest.importorskip("lightning.pytorch")

from opentelemetry.trace import StatusCode  # noqa: E402

from reliant_forge.train.lightning import ReliantCallback, _RecordingCheckpointIO  # noqa: E402

from .train_helpers import Telemetry  # noqa: E402


@pytest.fixture(autouse=True)
def _quiet():
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")  # Lightning's num_workers and logger hints
        yield


class Tiny(L.LightningModule):
    def __init__(self, fail_at_step: int = 0, lr: float = 0.1) -> None:
        super().__init__()
        self.save_hyperparameters()
        self.layer = torch.nn.Linear(4, 1)

    def training_step(self, batch, batch_idx):
        if self.hparams.fail_at_step and self.trainer.global_step + 1 == self.hparams.fail_at_step:
            raise RuntimeError("loss went NaN")
        x, y = batch
        return torch.nn.functional.mse_loss(self.layer(x), y)

    def validation_step(self, batch, batch_idx):
        x, y = batch
        self.log("val_loss", torch.nn.functional.mse_loss(self.layer(x), y))

    def configure_optimizers(self):
        return torch.optim.SGD(self.parameters(), lr=self.hparams.lr)


def _loader(n: int = 8) -> "torch.utils.data.DataLoader":
    g = torch.Generator().manual_seed(0)
    x = torch.randn(n, 4, generator=g)
    return torch.utils.data.DataLoader(torch.utils.data.TensorDataset(x, x.sum(1, keepdim=True)), batch_size=2)


def _trainer(tmp_path, cb, **kw) -> "L.Trainer":
    kw.setdefault("max_epochs", 2)
    kw.setdefault("devices", 1)
    return L.Trainer(
        accelerator="cpu",
        callbacks=[cb, *kw.pop("callbacks", [])],
        logger=False,
        enable_progress_bar=False,
        enable_model_summary=False,
        num_sanity_val_steps=kw.pop("num_sanity_val_steps", 0),
        default_root_dir=str(tmp_path),
        **kw,
    )


def _ckpt(tmp_path, every: int):
    return L.callbacks.ModelCheckpoint(dirpath=str(tmp_path / "ckpt"), every_n_train_steps=every, save_top_k=-1)


def test_fit_reports_optimizer_steps_scalars_and_checkpoints(tmp_path):
    tel = Telemetry()
    cb = ReliantCallback(tel.init(step_span_every=1))
    start = time.time()
    # 4 batches an epoch, 2 accumulated per optimizer step: 2 steps an epoch.
    trainer = _trainer(
        tmp_path, cb, accumulate_grad_batches=2, log_every_n_steps=1, callbacks=[_ckpt(tmp_path, 2)]
    )
    trainer.fit(Tiny(), _loader(), _loader(4))

    assert [s.attributes["ml.train.step"] for s in tel.ended("ml.train.step")] == [1, 2, 3, 4]
    assert [p.value for p in tel.points("ml.train.step")] == [4]
    assert [p.value for p in tel.points("ml.train.steps.total")] == [4]
    assert sum(p.value for p in tel.points("ml.train.samples")) == 16
    (dur,) = [p for p in tel.points("ml.train.step.duration") if "ml.step.phase" not in p.attributes]
    assert dur.count == 4
    # Each training batch's fetch is a data_wait, on the run and per rank:
    # 4 batches an epoch, 2 epochs, validation in between not counted.
    by_phase = {p.attributes.get("ml.step.phase"): p for p in tel.points("ml.train.rank.step.duration")}
    assert set(by_phase) == {None, "data_wait"}
    assert by_phase["data_wait"].count == 8 and by_phase["data_wait"].attributes["ml.rank"] == 0
    (beat,) = tel.points("ml.train.heartbeat")
    assert beat.value >= start

    recs = [r for r in tel.log_records() if r.attributes.get("ml.train.step") is not None]
    by_step = {}
    for r in recs:
        by_step.setdefault(r.attributes["ml.train.step"], {}).update(dict(r.body))
    assert sorted(by_step) == [1, 2, 3, 4]
    for step, body in by_step.items():
        assert body["lr-SGD"] == pytest.approx(0.1) and "loss" in body, (step, body)
    assert by_step[2]["epoch"] == 0.0 and by_step[4]["epoch"] == 1.0
    # Validation runs at each epoch's end; its result is recorded at that step.
    assert "val_loss" in by_step[2] and "val_loss" in by_step[4]

    saves = tel.ended("ml.checkpoint.save")
    assert [s.attributes["ml.checkpoint.step"] for s in saves] == [2, 4]
    for s in saves:
        assert s.attributes["ml.checkpoint.bytes"] > 0
        assert s.attributes["ml.checkpoint.fenced"] is False and s.attributes["ml.checkpoint.published"] is True
    assert [p.value for p in tel.points("ml.checkpoint.step")] == [4]
    (save_dur,) = [p for p in tel.points("ml.checkpoint.duration") if p.attributes["ml.checkpoint.op"] == "save"]
    assert save_dur.count == 2
    # The strategy gets its own CheckpointIO back.
    assert not isinstance(trainer.strategy.checkpoint_io, _RecordingCheckpointIO)


def test_resume_records_the_load_and_numbers_steps_on(tmp_path):
    first = _trainer(tmp_path, ReliantCallback(Telemetry().init()), max_steps=3, callbacks=[_ckpt(tmp_path, 3)])
    first.fit(Tiny(), _loader())
    (ckpt,) = (tmp_path / "ckpt").iterdir()

    tel = Telemetry()
    cb = ReliantCallback(tel.init(step_span_every=1))
    _trainer(tmp_path, cb, max_steps=5).fit(Tiny(), _loader(), ckpt_path=str(ckpt))

    (load,) = tel.ended("ml.checkpoint.load")
    assert load.attributes["ml.checkpoint.step"] == 3
    assert load.attributes["ml.checkpoint.bytes"] == ckpt.stat().st_size
    assert [s.attributes["ml.train.step"] for s in tel.ended("ml.train.step")] == [4, 5]
    assert [p.value for p in tel.points("ml.train.steps.total")] == [5]


def test_exception_is_recorded_on_its_step(tmp_path):
    tel = Telemetry()
    cb = ReliantCallback(tel.init(step_span_every=1))
    with pytest.raises(RuntimeError, match="loss went NaN"):
        _trainer(tmp_path, cb).fit(Tiny(fail_at_step=3), _loader())

    *ok, failed = tel.ended("ml.train.step")
    assert [s.attributes["ml.train.step"] for s in ok] == [1, 2]
    assert failed.attributes["ml.train.step"] == 3
    assert failed.status.status_code == StatusCode.ERROR
    assert [e.name for e in failed.events] == ["exception"]
    (err,) = [r for r in tel.log_records() if "exception.type" in r.attributes]
    assert err.attributes["exception.type"] == "RuntimeError"
    assert err.attributes["exception.message"] == "loss went NaN"
    assert "training_step" in err.attributes["exception.stacktrace"]
    assert err.attributes["ml.train.step"] == 3 and err.attributes["ml.rank"] == 0
    assert err.severity_text == "ERROR"


def test_callback_starts_the_run_and_records_params(tmp_path, monkeypatch):
    monkeypatch.setenv("FORGE_RUN", "lightning-run")
    monkeypatch.setenv("FORGE_RESTART_ATTEMPT", "1")
    tel = Telemetry()
    cb = ReliantCallback(configure=False, tracer_provider=tel.tp, meter_provider=tel.mp, logger_provider=tel.lp)
    assert cb.run is None
    _trainer(tmp_path, cb, max_steps=2).fit(Tiny(lr=0.05), _loader())

    assert cb.run.identity.run_id == "lightning-run" and cb.run.identity.attempt == 2
    (params,) = [r for r in tel.log_records() if dict(r.body).get("world_size") is not None]
    body = dict(params.body)
    assert body["lr"] == 0.05 and body["max_steps"] == 2 and body["accumulate_grad_batches"] == 1
    assert body["strategy"] == "SingleDeviceStrategy" and body["lightning.version"]
    span = tel.ended("ml.train.step")[0]
    assert span.attributes["ml.run.id"] == "lightning-run"  # an app provider: run attributes on the span


# -- two processes (ddp_spawn, gloo) ------------------------------------------


class _DumpingCallback(ReliantCallback):
    """Starts its run on in-memory providers in each spawned process and
    writes what it recorded to out/rank-<n>.json at teardown."""

    def __init__(self, out: str) -> None:
        super().__init__()
        self.out = out

    def _ensure(self):
        if self.run is None:
            self.tel = Telemetry()
            self.run = self.tel.init(run_id="ddp-run")
        return self.run

    def teardown(self, trainer, pl_module, stage):
        super().teardown(trainer, pl_module, stage)
        rank = self.run.identity.rank
        with open(os.path.join(self.out, f"rank-{rank}.json"), "w") as f:
            json.dump(
                {
                    "world": self.run.identity.world_size,
                    "saves": [s.attributes["ml.checkpoint.step"] for s in self.tel.ended("ml.checkpoint.save")],
                    "steps": [p.value for p in self.tel.points("ml.train.step")],
                },
                f,
            )


def test_ddp_checkpoints_are_recorded_on_the_rank_that_writes_them(tmp_path):
    out = tmp_path / "out"
    out.mkdir()
    trainer = _trainer(
        tmp_path,
        _DumpingCallback(str(out)),
        devices=2,
        strategy="ddp_spawn",
        max_steps=2,
        callbacks=[_ckpt(tmp_path, 2)],
    )
    trainer.fit(Tiny(), _loader())

    r0 = json.loads((out / "rank-0.json").read_text())
    r1 = json.loads((out / "rank-1.json").read_text())
    assert r0["world"] == r1["world"] == 2
    assert r0["saves"] == [2] and r1["saves"] == []  # DDP: Lightning writes from rank 0 alone
    assert r0["steps"] == r1["steps"] == [2]


def test_standalone_pytorch_lightning_trainer_accepts_the_callback(tmp_path):
    """With lightning.pytorch installed too, a standalone
    pytorch_lightning.Trainer runs the callback and its CheckpointIO."""
    pl = pytest.importorskip("pytorch_lightning")

    class StandaloneTiny(pl.LightningModule):
        def __init__(self) -> None:
            super().__init__()
            self.layer = torch.nn.Linear(4, 1)

        def training_step(self, batch, batch_idx):
            x, y = batch
            return torch.nn.functional.mse_loss(self.layer(x), y)

        def configure_optimizers(self):
            return torch.optim.SGD(self.parameters(), lr=0.1)

    tel = Telemetry()
    cb = ReliantCallback(tel.init(step_span_every=1))
    assert isinstance(cb, pl.Callback) and isinstance(cb, L.Callback)
    ckpt = pl.callbacks.ModelCheckpoint(dirpath=str(tmp_path / "ckpt"), every_n_train_steps=2, save_top_k=-1)
    pl.Trainer(
        accelerator="cpu", devices=1, max_steps=2, callbacks=[cb, ckpt], logger=False,
        enable_progress_bar=False, enable_model_summary=False, default_root_dir=str(tmp_path),
    ).fit(StandaloneTiny(), _loader())

    assert [s.attributes["ml.train.step"] for s in tel.ended("ml.train.step")] == [1, 2]
    (save,) = tel.ended("ml.checkpoint.save")
    assert save.attributes["ml.checkpoint.step"] == 2 and save.attributes["ml.checkpoint.bytes"] > 0


def test_ddp_comm_times_the_exposed_all_reduce(tmp_path, monkeypatch):
    """ddp_comm=True registers the timed comm hook on the strategy's DDP model
    (a one-process gloo world here), and each optimizer step records its
    exposed communication as comm_exposed; a second hook is refused with a
    warning, never an error."""
    import torch.distributed as dist
    from types import SimpleNamespace

    from torch.nn.parallel import DistributedDataParallel as DDP

    from .test_train_torch_faults import _free_port

    monkeypatch.setenv("MASTER_ADDR", "127.0.0.1")
    monkeypatch.setenv("MASTER_PORT", str(_free_port()))
    dist.init_process_group("gloo", rank=0, world_size=1)
    try:
        tel = Telemetry()
        run = tel.init()
        model = DDP(torch.nn.Linear(4, 1))
        trainer = SimpleNamespace(strategy=SimpleNamespace(model=model))
        cb = ReliantCallback(run, ddp_comm=True)
        cb.on_train_start(trainer, None)
        assert cb._comm_timer is not None
        for n in range(2):
            with run.step(n):
                model(torch.randn(2, 4)).sum().backward()
        by_phase = {p.attributes.get("ml.step.phase"): p for p in tel.points("ml.train.rank.step.duration")}
        assert by_phase["comm_exposed"].count == 2 and by_phase["comm_exposed"].sum >= 0

        again = ReliantCallback(run, ddp_comm=True)
        again.on_train_start(trainer, None)  # DDP takes one comm hook
        assert again._comm_timer is None
    finally:
        dist.destroy_process_group()
