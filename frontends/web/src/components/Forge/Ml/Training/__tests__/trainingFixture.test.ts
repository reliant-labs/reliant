// Copyright (c) 2026 Reliant Labs

/**
 * The Training fixture (fixtures/shop/model/ml/training.ts) against the
 * world's story: the hero run's attempts are V3_ATTEMPTS exactly, each
 * recovery's stages add up to the gap it covers, every cost adds up, and
 * every checkpoint id an attempt, recovery or event names resolves.
 */

import { create, toBinary } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import {
  GetMlQueuesResponseSchema,
  GetMlRunResponseSchema,
  ListMlExperimentsResponseSchema,
  ListMlRunsResponseSchema,
  MlAttemptEndReason,
  MlCheckpointStatus,
  MlEventKind,
  MlEventSchema,
  MlPhaseState,
  MlRunBadge,
  MlRunState,
  MlSubjectKind,
  type GetMlQueuesRequest,
  type GetMlRunResponse,
  type ListMlExperimentsRequest,
  type ListMlRunsRequest,
  type GetMlRunRequest,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { timestampMs } from "@bufbuild/protobuf/wkt";

import { queuesAnswers } from "@/fixtures/shop/model/ml/queues";
import { recoveryGapSeconds, trainingAnswers, trainingEventsAndAlerts, V3_RECOVERIES, V3_SPECS } from "@/fixtures/shop/model/ml/training";
import { ALERTS, attemptId, BAD_NODE, checkpointId, EXPERIMENTS, HOT_NODE, QUEUES, RAY_DISTILL, RAY_EMBED_PENDING, RAY_TRAIN, RAY_VERSION, RUNS, SPARE_NODE, V3_ATTEMPTS } from "@/fixtures/shop/model/ml/world";
import { failureCards, isRayRun, latestLoss, rayTracked, rayUntracked, scopedNumbers, unrecordedFailures } from "../trainingModel";

const NOW = Date.UTC(2026, 10, 26, 3, 0);
const now = () => NOW;
const ms = (t: { seconds: bigint; nanos: number } | undefined) => (t ? timestampMs(t as never) - NOW : null);

function getRun(run: string): GetMlRunResponse {
  const answer = trainingAnswers.getMlRun!({ orgId: "o", run } as GetMlRunRequest, now);
  expect(answer).toBeDefined();
  return create(GetMlRunResponseSchema, answer!);
}

describe("training fixture: the hero run", () => {
  const v3 = getRun(RUNS.v3.id);
  const run = v3.run!;

  it("answers by id and by name", () => {
    expect(getRun(RUNS.v3.name).run?.id).toBe(RUNS.v3.id);
    expect(trainingAnswers.getMlRun!({ orgId: "o", run: "nope" } as GetMlRunRequest, now)).toBeUndefined();
  });

  it("has every attempt of V3_ATTEMPTS, with its times and steps", () => {
    for (const def of V3_ATTEMPTS) {
      const a = run.phases.find((p) => p.key === def.phase)!.attempts.find((x) => x.n === def.n)!;
      expect(a, `${def.phase} a${def.n}`).toBeDefined();
      expect(ms(a.queuedAt)).toBeCloseTo(def.queuedAt, -3);
      expect(ms(a.runningAt)).toBeCloseTo(def.runningAt, -3);
      if (def.endedAt === null) expect(a.endedAt).toBeUndefined();
      else expect(ms(a.endedAt)).toBeCloseTo(def.endedAt, -3);
      expect(Number(a.startStep)).toBe(def.startStep);
      expect(Number(a.endStep)).toBe(def.endStep);
      const lost = def.end === "completed" || def.end === "running" ? 0 : def.endStep - def.lastCheckpointStep;
      expect(Number(a.stepsLost)).toBe(lost);
      expect(a.worldSize).toBe(64);
      expect(a.deviceUuids).toHaveLength(64);
      expect(a.workload?.name).toBe(`${RUNS.v3.name}-${def.phase}-a${def.n}`);
    }
  });

  it("recovers each failure in stages that add up to the gap between attempts", () => {
    for (const [key, r] of Object.entries(V3_RECOVERIES)) {
      const [phase, n] = key.split("/");
      const next = V3_SPECS.find((a) => a.phase === phase && a.n === Number(n))!;
      const prev = V3_SPECS.find((a) => a.phase === phase && a.n === Number(n) - 1)!;
      expect(recoveryGapSeconds(r), key).toBe((next.runningAt - prev.endedAt!) / 1000);
      expect(r.stages.map(([s]) => s)).toEqual(["detect", "drain", "reschedule", "image pull", "NCCL init", "checkpoint load", "first step"]);
    }
    const a3 = run.phases.find((p) => p.key === "sft")!.attempts.find((a) => a.n === 3)!;
    expect(a3.recovery?.automatic).toBe(true);
    expect(a3.recovery?.alertId).toBe(ALERTS.xidFatal);
    expect(a3.recovery?.hotSpareNodeId).toContain(SPARE_NODE);
    expect(a3.recovery?.cordonedNodeIds[0]).toContain(BAD_NODE);
    // (recovery seconds + 750 steps × 10 s) × 64 GPUs.
    expect(a3.recovery!.gpuHoursLost).toBeCloseTo(((a3.recovery!.totalSeconds + 750 * 10) * 64) / 3600, 6);
    expect(a3.recovery!.usdLost).toBeCloseTo(a3.recovery!.gpuHoursLost * 2.85, 6);
  });

  it("adds up its costs: attempts → phases → run → cost cells", () => {
    let sum = 0;
    for (const p of run.phases) {
      const attempts = p.attempts.reduce((s, a) => s + (a.cost?.gpuHours ?? 0), 0);
      expect(p.cost?.gpuHours ?? 0).toBeCloseTo(attempts, 6);
      for (const c of p.cost?.byCategory ?? []) expect(c.gpuHours, `${p.key} ${c.category}`).toBeGreaterThanOrEqual(0);
      sum += p.cost?.gpuHours ?? 0;
    }
    expect(run.cost!.gpuHours).toBeCloseTo(sum, 6);
    const cells = v3.cost!.cells;
    expect(cells.reduce((s, c) => s + c.gpuHours, 0)).toBeCloseTo(run.cost!.gpuHours, 6);
    expect(cells.reduce((s, c) => s + c.usd, 0)).toBeCloseTo(run.cost!.usd, 6);
    expect(run.cost!.byCategory.reduce((s, c) => s + c.usd, 0)).toBeCloseTo(run.cost!.usd, 6);
    expect(run.goodput).toBeGreaterThan(0.6);
    expect(run.goodput).toBeLessThan(0.95);
  });

  it("names only checkpoints it has, and resumes only from durable ones", () => {
    const byId = new Map(v3.checkpoints.map((c) => [c.id, c]));
    for (const c of v3.checkpoints) {
      expect(c.runId).toBe(RUNS.v3.id);
      expect(c.id).toBe(checkpointId(RUNS.v3.id, c.phaseKey, Number(c.step)));
    }
    for (const p of run.phases)
      for (const a of p.attempts) {
        for (const id of [a.resumedFromCheckpointId, a.recovery?.resumedFromCheckpointId].filter(Boolean)) {
          expect(byId.get(id!)?.status, id).toBe(MlCheckpointStatus.DURABLE);
        }
      }
    expect(byId.get(checkpointId(RUNS.v3.id, "sft", 32750))).toBeUndefined();
    expect(byId.get(checkpointId(RUNS.v3.id, "sft", 12400))).toBeUndefined();
    expect(byId.get(checkpointId(RUNS.v3.id, "pretrain", 6400))?.status).toBe(MlCheckpointStatus.PARTIAL);
    expect(byId.get(checkpointId(RUNS.v3.id, "sft", 40000))?.evalRunIds).toHaveLength(2);
  });

  it("has 64 ranks on sft attempt 3, rank 37 the straggler on the hot node", () => {
    const a3 = run.phases.find((p) => p.key === "sft")!.attempts.find((a) => a.n === 3)!;
    expect(a3.ranks).toHaveLength(64);
    const r37 = a3.ranks.find((r) => r.rank === 37)!;
    expect(r37.straggler).toBe(true);
    expect(r37.nodeId).toContain(HOT_NODE);
    expect([r37.dp, r37.tp, r37.localRank]).toEqual([4, 5, 5]);
    const other = a3.ranks.find((r) => r.rank === 3)!;
    expect(r37.computeMsP50 / other.computeMsP50).toBeCloseTo(1.18, 1);
    expect(other.commExposedMsP50).toBeGreaterThan(r37.commExposedMsP50);
    expect(a3.ranks.some((r) => r.nodeId.includes(BAD_NODE))).toBe(false);
  });

  it("has a step breakdown that sums to the step", () => {
    const share = v3.stepBreakdown.reduce((s, x) => s + x.share, 0);
    expect(share).toBeCloseTo(1, 6);
  });
});

describe("training fixture: the wire", () => {
  it("encodes every run's detail and the list to binary (ints are ints)", () => {
    const runs = create(ListMlRunsResponseSchema, trainingAnswers.listMlRuns!({ orgId: "o" } as ListMlRunsRequest, now)!);
    expect(() => toBinary(ListMlRunsResponseSchema, runs)).not.toThrow();
    for (const r of runs.runs) expect(() => toBinary(GetMlRunResponseSchema, getRun(r.id)), r.name).not.toThrow();
    const ev = trainingEventsAndAlerts.events!({ subject: { kind: MlSubjectKind.RUN, id: RUNS.v3.id, label: "" }, kinds: [] }, now)!.events.map((e) => create(MlEventSchema, e));
    for (const e of ev) expect(() => toBinary(MlEventSchema, e)).not.toThrow();
  });
});

describe("training fixture: lists, events, alerts", () => {
  it("lists every run and both experiments", () => {
    const runs = create(ListMlRunsResponseSchema, trainingAnswers.listMlRuns!({ orgId: "o" } as ListMlRunsRequest, now)!).runs;
    expect(runs.map((r) => r.id).sort()).toEqual(Object.values(RUNS).map((r) => r.id).sort());
    expect(runs.every((r) => r.phases.every((p) => p.attempts.every((a) => a.ranks.length === 0)))).toBe(true);
    const exps = create(ListMlExperimentsResponseSchema, trainingAnswers.listMlExperiments!({ orgId: "o" } as ListMlExperimentsRequest, now)!).experiments;
    expect(exps.map((e) => e.id)).toEqual([EXPERIMENTS.support.id, EXPERIMENTS.reranker.id]);
    expect(exps[0].bestRunId).toBe(RUNS.v3.id);
    expect(runs.find((r) => r.id === RUNS.dpo.id)?.state).toBe(MlRunState.QUEUED);
  });

  const events = (kind: MlSubjectKind, id: string) =>
    (trainingEventsAndAlerts.events!({ subject: { kind, id, label: "" }, kinds: [] }, now)?.events ?? []).map((e) => create(MlEventSchema, e));

  it("scopes events to the subject, newest first", () => {
    const a2 = events(MlSubjectKind.ATTEMPT, attemptId(RUNS.v3.id, "sft", 2));
    expect(a2.some((e) => e.kind === MlEventKind.XID)).toBe(true);
    expect(a2.every((e) => e.kind !== MlEventKind.STRAGGLER)).toBe(true);
    const all = events(MlSubjectKind.RUN, RUNS.v3.id);
    const times = all.map((e) => timestampMs(e.at!));
    expect([...times].sort((a, b) => b - a)).toEqual(times);
    expect(events(MlSubjectKind.CHECKPOINT, checkpointId(RUNS.v3.id, "sft", 40000)).some((e) => e.kind === MlEventKind.EVAL)).toBe(true);
    expect(events(MlSubjectKind.NODE, "x")).toHaveLength(0);
    expect(events(MlSubjectKind.ORG, "").length).toBeGreaterThan(5);
  });

  it("lists the run's alert rules, every one also in the org's list", () => {
    const alerts = (kind: MlSubjectKind, id: string) => trainingEventsAndAlerts.alerts!({ subject: { kind, id, label: "" } }, now)?.alerts ?? [];
    expect(alerts(MlSubjectKind.RUN, RUNS.v3.id).map((a) => a.id)).toContain(ALERTS.xidFatal);
    const org = alerts(MlSubjectKind.ORG, "").map((a) => a.id);
    expect(org).toEqual(alerts(MlSubjectKind.RUN, RUNS.v3.id).map((a) => a.id));
    expect(org).toContain(ALERTS.straggler);
    expect(alerts(MlSubjectKind.RUN, RUNS.v3.id).find((a) => a.id === ALERTS.lossSpike)?.autoActionEnabled).toBe(false);
  });
});

describe("training fixture: the KubeRay runs", () => {
  const list = () => create(ListMlRunsResponseSchema, trainingAnswers.listMlRuns!({ orgId: "o" } as ListMlRunsRequest, now)!).runs;
  const queues = () => create(GetMlQueuesResponseSchema, queuesAnswers.getMlQueues!({ orgId: "o" } as GetMlQueuesRequest, now)!);

  it("shapes each run as control-plane does: observed, untracked, the orchestrator on the phase and the run, Ray params, nothing from pods", () => {
    for (const key of [RUNS.rayDistill, RUNS.rayEmbed, RUNS.rayDev]) {
      const { run } = getRun(key.name);
      const phase = run!.phases[0];
      expect(run!.launchedVia, key.name).toBe("observed");
      expect(run!.badges).toEqual([MlRunBadge.UNTRACKED]);
      expect(run!.phases).toHaveLength(1);
      expect(phase.key).toBe("train");
      expect(run!.orchestrator).toBe(phase.orchestrator);
      expect(isRayRun(run!)).toBe(true);
      expect(Number(run!.step) + Number(run!.totalSteps)).toBe(0);
      expect(run!.cost).toBeUndefined();
      for (const a of phase.attempts) {
        expect(a.nodeIds).toEqual([]);
        expect(a.podStart).toBeUndefined();
        expect(a.recovery).toBeUndefined();
        expect(a.ranks).toEqual([]);
      }
      expect(getRun(key.id).run?.name).toBe(key.name);
    }
  });

  it("a RayJob that succeeded on its second Ray cluster, one Workload admitting both", () => {
    const { run, checkpoints } = getRun(RUNS.rayDistill.name);
    const [a1, a2] = run!.phases[0].attempts;
    expect(run!.phases[0].orchestrator).toBe("RayJob");
    expect(run!.state).toBe(MlRunState.SUCCEEDED);
    expect(run!.restarts).toBe(1);
    expect(run!.params).toEqual({ "ray.version": RAY_VERSION, "ray.submission_mode": "K8sJobMode" });
    expect([a1.n, a1.state, a1.endReason]).toEqual([1, MlPhaseState.FAILED, MlAttemptEndReason.UNKNOWN]);
    expect([a2.n, a2.endReason]).toEqual([2, MlAttemptEndReason.COMPLETED]);
    expect(ms(a2.queuedAt)).toBe(ms(a1.endedAt));
    expect(a1.workload?.name).toBe(RAY_DISTILL.workload);
    expect(a2.workload?.name).toBe(RAY_DISTILL.workload);
    expect(a1.worldSize).toBe(1 + RAY_DISTILL.workers);
    expect(run!.accelerators).toBe(RAY_DISTILL.gpus);
    expect(checkpoints).toEqual([]);
    expect(unrecordedFailures(run!).map((r) => [r.failed.n, r.next?.n])).toEqual([[1, 2]]);
    expect(failureCards(run!)).toEqual([]);
  });

  it("a RayJob Kueue holds is a pending workload of team-research, naming its run", () => {
    const { run } = getRun(RUNS.rayEmbed.name);
    const a = run!.phases[0].attempts[0];
    expect(run!.state).toBe(MlRunState.QUEUED);
    expect(a.state).toBe(MlPhaseState.QUEUED);
    expect(a.runningAt).toBeUndefined();
    const pending = queues().pending.find((p) => p.name === a.workload?.name)!;
    expect(pending.queueId).toBe(QUEUES.research.id);
    expect(pending.gpus).toBe(RAY_EMBED_PENDING.gpus);
    expect(pending.subject?.id).toBe(attemptId(RUNS.rayEmbed.id, "train", 1));
    expect(ms(a.queuedAt)).toBe(-pending.waitingSeconds * 1000);
  });

  it("a Ray Train RayJob tracked by forge's SDK: steps, loss and checkpoints on the Ray cluster that wrote them", () => {
    const { run, checkpoints, stepBreakdown, health } = getRun(RUNS.rayTrain.name);
    const [a1, a2] = run!.phases[0].attempts;
    expect(isRayRun(run!)).toBe(true);
    expect(rayTracked(run!)).toBe(true);
    expect(rayUntracked(run!)).toBe(false);
    expect(run!.badges).toEqual([]);
    expect([Number(run!.step), Number(run!.totalSteps)]).toEqual([RAY_TRAIN.totalSteps, RAY_TRAIN.totalSteps]);
    expect(latestLoss(run!)).toEqual({ key: "loss", value: 0.2117 });
    expect([Number(a1.startStep), Number(a1.endStep), Number(a1.stepsLost)]).toEqual([1, 1400, 400]);
    expect([Number(a2.startStep), Number(a2.endStep), a2.resumedFromCheckpointId]).toEqual([1001, 3000, checkpointId(RUNS.rayTrain.id, "train", 1000)]);
    expect(checkpoints.map((c) => [c.attempt, Number(c.step)])).toEqual(RAY_TRAIN.checkpoints.map(([n, step]) => [n, step]));
    expect(stepBreakdown.map((s) => s.stage)).toEqual(["forward", "backward", "optimizer"]);
    expect(health.map((h) => [h.key, h.status])).toEqual([["tracking", "ok"]]);
    for (const a of run!.phases[0].attempts) {
      expect(a.nodeIds).toEqual([]);
      expect(a.recovery).toBeUndefined();
    }
    // The untracked Ray runs stay as they were.
    for (const key of [RUNS.rayDistill, RUNS.rayEmbed, RUNS.rayDev]) expect(rayUntracked(getRun(key.name).run!)).toBe(true);
  });

  it("a standalone RayCluster, running, CPU only and outside Kueue", () => {
    const { run } = getRun(RUNS.rayDev.name);
    const a = run!.phases[0].attempts[0];
    expect(run!.phases[0].orchestrator).toBe("RayCluster");
    expect(run!.state).toBe(MlRunState.RUNNING);
    expect(run!.accelerators).toBe(0);
    expect(run!.params["ray.version"]).toBe(RAY_VERSION);
    expect(a.workload).toBeUndefined();
    expect(a.endedAt).toBeUndefined();
  });

  it("lists the Ray runs after the observed reranker job, never under an experiment", () => {
    const names = list().map((r) => r.name);
    const at = names.indexOf(RUNS.reranker.name);
    expect(names.slice(at + 1, at + 5).sort()).toEqual([RUNS.rayDev.name, RUNS.rayDistill.name, RUNS.rayEmbed.name, RUNS.rayTrain.name].sort());
    const support = trainingAnswers.listMlRuns!({ orgId: "o", experimentId: EXPERIMENTS.support.id } as ListMlRunsRequest, now)!.runs ?? [];
    expect(support.some((r) => r.id === RUNS.rayDev.id)).toBe(false);
  });
});

describe("the run page's header numbers follow its scope", () => {
  it("read the whole run, a phase, then an attempt", () => {
    const run = getRun(RUNS.v3.id).run!;
    const sft = run.phases.find((p) => p.key === "sft")!;
    const a2 = sft.attempts.find((a) => a.n === 2)!;
    const whole = scopedNumbers(run, sft, null, false, NOW);
    expect(whole.scopeLabel).toBe("whole run");
    expect(whole.lost.count).toBe(3);
    const phase = scopedNumbers(run, sft, null, true, NOW);
    expect(phase.scopeLabel).toBe("sft (3 attempts)");
    expect(phase.lost.count).toBe(2);
    const attempt = scopedNumbers(run, sft, a2, true, NOW);
    expect(attempt.scopeLabel).toBe("sft attempt 2");
    expect(attempt.step).toBe(32_750);
    expect(attempt.lost.count).toBe(1);
    expect(attempt.etaSeconds).toBeNull();
    expect(attempt.ranSeconds).toBeGreaterThan(0);
  });
});
