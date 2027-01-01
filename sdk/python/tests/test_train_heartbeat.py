"""reliant_forge.train's per-rank heartbeat (ml.train.heartbeat) and per-rank
phase times (ml.train.rank.step.duration with ml.step.phase), what the
control plane's hang-detected and straggler-rank rules read."""

from __future__ import annotations

import time

import pytest

from reliant_forge.train import _attrs as A

from .train_helpers import Telemetry


@pytest.fixture(autouse=True)
def clean_env(monkeypatch):
    for k in ("FORGE_RUN", "FORGE_ATTEMPT", "FORGE_RESTART_ATTEMPT", "RANK", "WORLD_SIZE", "LOCAL_RANK",
              "FORGE_CHECKPOINT_ROOT", "FORGE_CHECKPOINT_DIR"):
        monkeypatch.delenv(k, raising=False)


@pytest.fixture
def tel():
    t = Telemetry()
    yield t
    for p in (t.tp, t.mp, t.lp):
        p.shutdown()


def _beat(tel, rank=0):
    """The heartbeat value reported for ``rank`` at this collection."""
    vals = [p.value for p in tel.points("ml.train.heartbeat") if p.attributes["ml.rank"] == rank]
    assert len(vals) == 1, vals
    return vals[0]


def test_heartbeat_is_reported_at_every_collection_with_the_last_beat(tel):
    before = time.time()
    run = tel.init(rank=1, world_size=2)
    first = _beat(tel, rank=1)
    assert before <= first <= time.time()  # init beats
    # No beat since: the next collection reports the same value again (the
    # export thread observes it, the loop does not have to run).
    assert _beat(tel, rank=1) == first
    time.sleep(0.01)
    run.heartbeat()
    assert _beat(tel, rank=1) > first
    (m,) = [m for n, m in tel.metrics().items() if n == "ml.train.heartbeat"]
    assert m.unit == "s"
    (p,) = m.data.data_points
    assert {"ml.run.id", "ml.attempt", "ml.world_size", "ml.rank"} == set(p.attributes)


def test_steps_phases_and_checkpoints_beat(tel, tmp_path):
    run = tel.init(checkpoint_root=tmp_path)
    marks = []

    def mark():
        marks.append(_beat(tel))
        time.sleep(0.005)

    mark()
    with run.step(0):
        mark()  # entering the step beat
        with run.phase("forward"):
            mark()
        mark()
    mark()
    run.checkpoints.save(0, b"state")
    mark()
    run.checkpoints.load()
    mark()
    run.record_phase("data_wait", 0.1)
    mark()
    assert marks == sorted(marks) and len(set(marks)) == len(marks), marks


def test_a_closed_run_stops_reporting(tel):
    run = tel.init()
    assert tel.points("ml.train.heartbeat")
    run.close()
    assert tel.points("ml.train.heartbeat") == []


def test_two_runs_on_one_meter_both_report():
    t = Telemetry()
    try:
        a = t.init(run_id="a", rank=0, world_size=2)
        b = t.init(run_id="b", rank=1, world_size=2)
        got = {(p.attributes["ml.run.id"], p.attributes["ml.rank"]) for p in t.points("ml.train.heartbeat")}
        assert got == {("a", 0), ("b", 1)}
        a.close()
        got = {(p.attributes["ml.run.id"], p.attributes["ml.rank"]) for p in t.points("ml.train.heartbeat")}
        assert got == {("b", 1)}
        b.close()
    finally:
        for p in (t.tp, t.mp, t.lp):
            p.shutdown()


def _rank_points(tel):
    return {p.attributes.get("ml.step.phase"): p for p in tel.points("ml.train.rank.step.duration")}


def test_data_wait_and_comm_exposed_are_recorded_per_rank(tel):
    run = tel.init(rank=1, world_size=2)
    with run.step(0):
        with run.phase("data_wait"):
            time.sleep(0.01)
        with run.phase("forward"):
            pass
        with run.phase("comm_exposed"):
            time.sleep(0.02)
    pts = _rank_points(tel)
    # The whole step keeps no phase; only the two phases ranks differ by are
    # per rank (forward stays a run-level phase).
    assert set(pts) == {None, "data_wait", "comm_exposed"}
    for p in pts.values():
        assert p.attributes["ml.rank"] == 1 and p.count == 1
    assert pts["comm_exposed"].sum >= 0.02 and pts["data_wait"].sum >= 0.01
    assert pts[None].sum >= pts["comm_exposed"].sum + pts["data_wait"].sum
    run_phases = {p.attributes.get("ml.step.phase") for p in tel.points("ml.train.step.duration")}
    assert run_phases == {None, "data_wait", "forward", "comm_exposed"}


def test_record_phase_records_a_phase_timed_elsewhere(tel):
    run = tel.init()
    run.record_phase("comm_exposed", 0.25)
    assert _rank_points(tel)["comm_exposed"].sum == 0.25
    with pytest.raises(ValueError):
        run.record_phase("warmup", 1)


def test_step_histograms_have_step_time_buckets(tel):
    run = tel.init()
    with run.step(0):
        pass
    for name in ("ml.train.step.duration", "ml.train.rank.step.duration"):
        (p,) = tel.points(name)
        assert tuple(p.explicit_bounds) == A.STEP_BUCKETS, name
    assert A.STEP_BUCKETS == tuple(sorted(A.STEP_BUCKETS)) and A.STEP_BUCKETS[0] == 0.001


def test_step_end_hooks_run_before_the_step_records(tel):
    run = tel.init()
    seen = []
    run._step_end_hooks.append(lambda: run.record_phase("comm_exposed", 0.5) or seen.append(True))
    with run.step(0):
        pass
    assert seen == [True]
    assert _rank_points(tel)["comm_exposed"].sum == 0.5
