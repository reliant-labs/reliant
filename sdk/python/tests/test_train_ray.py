"""reliant_forge.train.ray under a real Ray Train run: a two-worker
DataParallelTrainer on a local CPU Ray cluster, telemetry recorded in memory
in each worker. Skipped without ray[train] (``reliant-forge[ray]``)."""

from __future__ import annotations

import json
import os

import pytest

ray = pytest.importorskip("ray", reason="reliant_forge.train.ray needs ray[train]: pip install 'reliant-forge[ray]'")
pytest.importorskip("ray.train", reason="reliant_forge.train.ray needs ray[train]: pip install 'reliant-forge[ray]'")

from reliant_forge.train import ray as forge_ray  # noqa: E402

STEPS = 4
CKPT_STEP = 2


def test_identity_from_the_template_env():
    env = {"FORGE_RAY_CLUSTER": "embed-corpus-abc12", "K8S_NAMESPACE": "ml"}
    assert forge_ray.ray_identity(env) == {
        "run_id": "ray:ml/embed-corpus-abc12",
        "resource_attributes": {"ray.cluster.name": "embed-corpus-abc12", "k8s.namespace.name": "ml"},
    }
    # FORGE_RUN wins; the cluster still rides on the resource for the join.
    assert forge_ray.ray_identity({**env, "FORGE_RUN": "uid-1"})["run_id"] == "uid-1"
    assert forge_ray.ray_identity({**env, "K8S_NAMESPACE": "", "POD_NAMESPACE": "team"})["run_id"] == "ray:team/embed-corpus-abc12"


def test_identity_without_a_cluster_leaves_the_run_to_train_init(monkeypatch):
    monkeypatch.setattr(forge_ray, "_SA_NAMESPACE", "/nonexistent")
    assert forge_ray.ray_identity({}) == {"run_id": None, "resource_attributes": {}}
    assert forge_ray.ray_identity({"FORGE_RAY_CLUSTER": "c"})["run_id"] is None  # no namespace


def test_init_refuses_the_ledger_fence():
    with pytest.raises(ValueError, match="not supported for Ray"):
        forge_ray.init(run_id="r", rank=0, world_size=1, configure=False, ledger="required")


def test_checkpoint_uri():
    class FS:
        def __init__(self, t):
            self.type_name = t

    class Ckpt:
        def __init__(self, path, t):
            self.path, self.filesystem = path, FS(t)

    assert forge_ray._uri(Ckpt("/mnt/ckpt/c1", "local")) == "file:///mnt/ckpt/c1"
    assert forge_ray._uri(Ckpt("bucket/exp/c1", "s3")) == "s3://bucket/exp/c1"
    assert forge_ray._uri(Ckpt("bucket/exp/c1", "gcs")) == "gs://bucket/exp/c1"


def _loop(config):
    """train_loop_per_worker: init, STEPS steps logged, one checkpoint from
    every rank at CKPT_STEP, then the in-memory telemetry to a file per rank."""
    import tempfile

    import ray.train
    from opentelemetry.sdk.metrics.export import MetricExporter, MetricExportResult
    from opentelemetry.sdk.trace.export.in_memory_span_exporter import InMemorySpanExporter

    try:
        from opentelemetry.sdk._logs.export import InMemoryLogRecordExporter as InMemoryLogExporter
    except ImportError:  # pragma: no cover - older SDKs
        from opentelemetry.sdk._logs.export import InMemoryLogExporter  # type: ignore

    from reliant_forge.train import _setup
    from reliant_forge.train import ray as forge_ray

    class Metrics(MetricExporter):
        def __init__(self):
            super().__init__()
            self.points = []

        def export(self, metrics_data, timeout_millis=10_000, **kw):
            for rm in metrics_data.resource_metrics:
                for sm in rm.scope_metrics:
                    for m in sm.metrics:
                        for p in m.data.data_points:
                            self.points.append({"name": m.name, "attributes": dict(p.attributes),
                                                "value": getattr(p, "value", None)})
            return MetricExportResult.SUCCESS

        def force_flush(self, timeout_millis=10_000):
            return True

        def shutdown(self, timeout_millis=30_000, **kw):
            pass

    # The OTLP exporters train.init would build from the OTEL_* env, swapped
    # for in-memory ones: the real configure path, resource included.
    exporters = (InMemorySpanExporter(), Metrics(), InMemoryLogExporter())
    _setup._otlp_exporters = lambda: exporters

    run = forge_ray.init(total_steps=STEPS, step_span_every=1)
    rank = run.identity.rank
    for step in run.steps(1, STEPS + 1):
        loss = 1.0 / step
        run.log(step, loss=loss)
        if step == CKPT_STEP:
            with tempfile.TemporaryDirectory() as d:
                with open(os.path.join(d, f"rank-{rank}.bin"), "wb") as f:
                    f.write(b"x" * 64)
                forge_ray.report({"loss": loss}, checkpoint=ray.train.Checkpoint.from_directory(d))
    run.close()

    spans, metrics, logs = exporters
    out = {
        "spans": [{"name": s.name, "attributes": dict(s.attributes), "resource": dict(s.resource.attributes)}
                  for s in spans.get_finished_spans()],
        "logs": [],
        "metrics": metrics.points,
    }
    for d in logs.get_finished_logs():
        rec = getattr(d, "log_record", d)
        resource = getattr(d, "resource", None) or rec.resource  # where the SDK version keeps it
        # The event name; an OpenTelemetry before 1.35 (Ray's images) carries it as event.name.
        name = getattr(rec, "event_name", None) or dict(rec.attributes).get("event.name")
        out["logs"].append({"event_name": name, "attributes": dict(rec.attributes),
                            "body": dict(rec.body), "resource": dict(resource.attributes)})
    with open(os.path.join(config["out"], f"rank-{rank}.json"), "w") as f:
        json.dump(out, f, default=str)


@pytest.fixture(scope="module")
def ray_cluster():
    import sys

    import ray.cloudpickle

    # The workers cannot import this test module: ship _loop by value.
    ray.cloudpickle.register_pickle_by_value(sys.modules[__name__])
    ray.init(
        num_cpus=3,
        include_dashboard=False,
        log_to_driver=False,
        runtime_env={"env_vars": {"FORGE_RAY_CLUSTER": "embed-corpus-abc12", "K8S_NAMESPACE": "ml",
                                  "OTEL_RESOURCE_ATTRIBUTES": "service.version=v3.0.0"}},
    )
    try:
        yield
    finally:
        ray.shutdown()


def test_two_worker_ray_train_run(ray_cluster, tmp_path):
    from ray.train import RunConfig, ScalingConfig

    try:  # Ray Train V2 (the default from Ray 2.5x), else V1
        from ray.train.v2._internal.constants import is_v2_enabled
    except ImportError:
        is_v2_enabled = lambda: False  # noqa: E731
    if is_v2_enabled():
        from ray.train.v2.api.data_parallel_trainer import DataParallelTrainer
    else:
        from ray.train.data_parallel_trainer import DataParallelTrainer

    out = tmp_path / "out"
    out.mkdir()
    result = DataParallelTrainer(
        _loop,
        train_loop_config={"out": str(out)},
        scaling_config=ScalingConfig(num_workers=2, use_gpu=False, resources_per_worker={"CPU": 1}),
        run_config=RunConfig(name="forge-ray-test", storage_path=str(tmp_path / "storage")),
    ).fit()
    persisted = result.checkpoint
    assert persisted is not None
    assert sorted(os.listdir(persisted.path)) == ["rank-0.bin", "rank-1.bin"]  # Ray merged both ranks' files

    ranks = {r: json.loads((out / f"rank-{r}.json").read_text()) for r in (0, 1)}
    for rank, got in ranks.items():
        # The run, attempt and the Ray cluster on the resource of every signal.
        for sig in got["spans"] + got["logs"]:
            res = sig["resource"]
            assert res["ml.run.id"] == "ray:ml/embed-corpus-abc12"
            assert res["ml.attempt"] == 1 and res["ml.world_size"] == 2
            assert res["ray.cluster.name"] == "embed-corpus-abc12" and res["k8s.namespace.name"] == "ml"
            assert res["service.version"] == "v3.0.0"
        # Rank attributes from ray.train.get_context(), per worker.
        steps = [s for s in got["spans"] if s["name"] == "ml.train.step"]
        assert [s["attributes"]["ml.train.step"] for s in steps] == list(range(1, STEPS + 1))
        assert {s["attributes"]["ml.rank"] for s in got["spans"]} == {rank}
        gauge = [p for p in got["metrics"] if p["name"] == "ml.train.step"]
        assert gauge and all(p["attributes"]["ml.rank"] == rank for p in gauge) and gauge[-1]["value"] == STEPS
        assert {p["name"] for p in got["metrics"]} >= {"ml.train.step.duration", "ml.train.steps.total", "ml.checkpoint.duration"}
        # The checkpoint reported to Ray, recorded as this rank's save.
        (save,) = [s for s in got["spans"] if s["name"] == "ml.checkpoint.save"]
        a = save["attributes"]
        assert a["ml.checkpoint.step"] == CKPT_STEP and a["ml.rank"] == rank
        assert a["ml.checkpoint.bytes"] == 64
        assert a["ml.checkpoint.published"] is True and a["ml.checkpoint.fenced"] is False
        assert a["ml.checkpoint.uri"] == "file://" + os.path.abspath(persisted.path)

    # Step scalars from the logging rank (0) only.
    logs0 = [r for r in ranks[0]["logs"] if r["event_name"] == "ml.train.step"]
    assert [(r["attributes"]["ml.train.step"], r["body"]["loss"]) for r in logs0] == [(s, 1.0 / s) for s in range(1, STEPS + 1)]
    assert all(r["attributes"]["ml.rank"] == 0 for r in logs0)
    assert not [r for r in ranks[1]["logs"] if r["event_name"] == "ml.train.step"]
