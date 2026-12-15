// Copyright (c) 2026 Reliant Labs

/**
 * The ML fixture world's KubeRay runs, shaped as control-plane derives them
 * (internal/mltraining, no proto change): one run per RayJob and one per
 * RayCluster no RayJob (or RayService) owns, observed from the cluster and
 * badged UNTRACKED. The phase is the implicit "train"; its orchestrator, and
 * the deprecated run-level one, is "RayJob" or "RayCluster"; its attempts are
 * the Ray clusters (the RayJob creates a new one per retry), each with a world
 * size of one head plus its workers; the run's accelerators are the cluster's
 * desired GPUs. Params carry `ray.version` and `ray.submission_mode`. Ray pods
 * are not collected, so there are no node ids, pod-start breakdowns, steps,
 * metrics, cost or goodput.
 *
 *   - reranker-distill-ray: a RayJob that succeeded on its second Ray cluster
 *     (the first one's job failed), 5 days ago, in the eval queue.
 *   - support-sft-embed-ray: a RayJob Kueue holds in team-research.
 *   - ray-dev-priya: a standalone RayCluster, running, CPU only.
 */

import type { DescMessage, MessageInitShape } from "@bufbuild/protobuf";

import {
  MlAttemptEndReason,
  MlPhaseKind,
  MlPhaseState,
  MlRunBadge,
  MlRunState,
  MlSubjectKind,
  type GetMlRunResponseSchema,
  type MlAttemptSchema,
  type MlKueueWorkloadSchema,
  type MlRunSchema,
} from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { at, CLUSTERS, hash, ML_PROJECT, POOLS, QUEUES, RAY_DEV, RAY_DISTILL, RAY_EMBED_PENDING, RAY_VERSION, RUNS } from "./world";

type Init<S extends DescMessage> = MessageInitShape<S>;
type RunInit = Init<typeof MlRunSchema>;
type AttemptInit = Init<typeof MlAttemptSchema>;
type DetailInit = Init<typeof GetMlRunResponseSchema>;
type Now = () => number;

const PHASE = "train";
const CLUSTER = CLUSTERS.train.id;

/** A stable Kubernetes-looking uid from a seed. */
const uid = (seed: string) => {
  const h = (part: string, n: number) => hash(`${seed}#${part}`).toString(16).padStart(8, "0").slice(0, n);
  return `${h("a", 8)}-${h("b", 4)}-${h("c", 4)}-${h("d", 4)}-${h("e", 8)}${h("f", 4)}`;
};

interface RaySpec {
  run: { id: string; name: string };
  orchestrator: "RayJob" | "RayCluster";
  state: MlRunState;
  phaseState: MlPhaseState;
  createdAt: number;
  endedAt?: number;
  gpus: number;
  product: string;
  queueId: string;
  params: Record<string, string>;
  attempts: AttemptInit[];
}

function workloadOf(name: string, queue: { localQueue: string; clusterQueue: string; cohort: string; flavor: string }, gpus: number, priorityClass: string, created: number, admitted: number | undefined, now: Now): Init<typeof MlKueueWorkloadSchema> {
  return {
    name,
    uid: uid(name),
    localQueue: queue.localQueue,
    clusterQueue: queue.clusterQueue,
    cohort: queue.cohort,
    priority: priorityClass === "research-normal" ? 100 : 50,
    priorityClass,
    createdAt: at(created, now),
    quotaReservedAt: admitted !== undefined ? at(admitted - 2000, now) : undefined,
    admittedAt: admitted !== undefined ? at(admitted, now) : undefined,
    flavor: queue.flavor,
    gpus,
  };
}

const EVAL = { localQueue: "ml-research/eval", clusterQueue: QUEUES.eval.name, cohort: QUEUES.eval.cohort, flavor: QUEUES.eval.flavor };
const RESEARCH = { localQueue: QUEUES.research.localQueues[0], clusterQueue: QUEUES.research.name, cohort: QUEUES.research.cohort, flavor: QUEUES.research.flavor };

function distillSpec(now: Now): RaySpec {
  const [a1, a2] = RAY_DISTILL.attempts;
  const wl = workloadOf(RAY_DISTILL.workload, EVAL, RAY_DISTILL.gpus, "research-low", a1.queuedAt, a1.admittedAt, now);
  const pods = 1 + RAY_DISTILL.workers;
  const spans = (a: (typeof RAY_DISTILL.attempts)[number]) => [
    { state: "queued", start: at(a.queuedAt, now), end: at(a.admittedAt, now) },
    { state: "starting", start: at(a.admittedAt, now), end: at(a.runningAt, now) },
    { state: "running", start: at(a.runningAt, now), end: at(a.endedAt, now) },
  ];
  return {
    run: RUNS.rayDistill,
    orchestrator: "RayJob",
    state: MlRunState.SUCCEEDED,
    phaseState: MlPhaseState.SUCCEEDED,
    createdAt: a1.queuedAt,
    endedAt: a2.endedAt,
    gpus: RAY_DISTILL.gpus,
    product: POOLS.a100.product,
    queueId: QUEUES.eval.id,
    params: { "ray.version": RAY_VERSION, "ray.submission_mode": "K8sJobMode" },
    attempts: [
      {
        n: 1,
        state: MlPhaseState.FAILED,
        endReason: MlAttemptEndReason.UNKNOWN,
        endDetail: "Ray job raysubmit_8kQx2nWfH5 FAILED: a worker died unexpectedly (OOMKilled); the RayJob retried on a new Ray cluster",
        queuedAt: at(a1.queuedAt, now),
        admittedAt: at(a1.admittedAt, now),
        runningAt: at(a1.runningAt, now),
        endedAt: at(a1.endedAt, now),
        worldSize: pods,
        spans: spans(a1),
        workload: wl,
      },
      {
        n: 2,
        state: MlPhaseState.SUCCEEDED,
        endReason: MlAttemptEndReason.COMPLETED,
        endDetail: "Ray job raysubmit_Lm4c9TqA2e SUCCEEDED",
        queuedAt: at(a2.queuedAt, now),
        admittedAt: at(a2.admittedAt, now),
        runningAt: at(a2.runningAt, now),
        endedAt: at(a2.endedAt, now),
        worldSize: pods,
        spans: spans(a2),
        workload: wl,
      },
    ],
  };
}

function embedSpec(now: Now): RaySpec {
  const queued = -RAY_EMBED_PENDING.waitingMs;
  return {
    run: RUNS.rayEmbed,
    orchestrator: "RayJob",
    state: MlRunState.QUEUED,
    phaseState: MlPhaseState.QUEUED,
    createdAt: queued,
    gpus: RAY_EMBED_PENDING.gpus,
    product: POOLS.h100.product,
    queueId: QUEUES.research.id,
    params: { "ray.submission_mode": "K8sJobMode" },
    attempts: [
      {
        n: 1,
        state: MlPhaseState.QUEUED,
        endReason: MlAttemptEndReason.UNSPECIFIED,
        queuedAt: at(queued, now),
        spans: [{ state: "queued", start: at(queued, now) }],
        workload: workloadOf(RAY_EMBED_PENDING.workload, RESEARCH, RAY_EMBED_PENDING.gpus, "research-normal", queued, undefined, now),
      },
    ],
  };
}

function devSpec(now: Now): RaySpec {
  return {
    run: RUNS.rayDev,
    orchestrator: "RayCluster",
    state: MlRunState.RUNNING,
    phaseState: MlPhaseState.RUNNING,
    createdAt: RAY_DEV.createdAt,
    gpus: 0,
    product: "",
    queueId: "",
    params: { "ray.version": RAY_VERSION },
    attempts: [
      {
        n: 1,
        state: MlPhaseState.RUNNING,
        endReason: MlAttemptEndReason.UNSPECIFIED,
        queuedAt: at(RAY_DEV.createdAt, now),
        runningAt: at(RAY_DEV.readyAt, now),
        worldSize: 1 + RAY_DEV.workers,
        spans: [
          { state: "starting", start: at(RAY_DEV.createdAt, now), end: at(RAY_DEV.readyAt, now) },
          { state: "running", start: at(RAY_DEV.readyAt, now) },
        ],
      },
    ],
  };
}

function buildRayRun(s: RaySpec, now: Now): RunInit {
  const started = s.attempts.find((a) => a.runningAt)?.runningAt;
  const last = s.attempts[s.attempts.length - 1];
  return {
    id: s.run.id,
    name: s.run.name,
    project: ML_PROJECT,
    state: s.state,
    badges: [MlRunBadge.UNTRACKED],
    createdAt: at(s.createdAt, now),
    startedAt: started,
    endedAt: s.endedAt !== undefined ? at(s.endedAt, now) : undefined,
    currentPhaseKey: PHASE,
    accelerators: s.gpus,
    acceleratorProduct: s.product,
    restarts: s.attempts.length - 1,
    params: s.params,
    clusterIds: [CLUSTER],
    launchedVia: "observed",
    orchestrator: s.orchestrator,
    phases: [
      {
        key: PHASE,
        kind: MlPhaseKind.CUSTOM,
        label: PHASE,
        state: s.phaseState,
        clusterId: CLUSTER,
        queueId: s.queueId,
        orchestrator: s.orchestrator,
        startedAt: s.attempts[0]?.queuedAt,
        endedAt: last?.endedAt,
        attempts: s.attempts,
        accelerators: s.gpus,
        worldSize: last?.worldSize ?? 0,
      },
    ],
  };
}

const SPECS = [distillSpec, embedSpec, devSpec];

/** The Ray runs, newest first (the list shape and the detail's run are the same: a Ray attempt has no ranks). */
export function rayRuns(now: Now): RunInit[] {
  return SPECS.map((f) => buildRayRun(f(now), now)).sort((a, b) => Number(b.createdAt?.seconds ?? 0n) - Number(a.createdAt?.seconds ?? 0n));
}

/** A Ray run's GetMlRun: the run, one "not tracked" health check, and nothing a Ray run never reports. */
export function rayRunDetail(key: string, now: Now): DetailInit | undefined {
  const run = rayRuns(now).find((r) => r.id === key || r.name === key);
  if (!run) return undefined;
  return {
    run,
    checkpoints: [],
    health: [
      {
        key: "tracking",
        status: "not-collected",
        title: "Not tracked",
        detail: `Observed from the cluster (${run.orchestrator}): Reliant reads the ${run.orchestrator === "RayJob" ? "RayJob and its Ray clusters" : "RayCluster"}, not the Ray pods. Steps, loss, ranks, nodes and pod start are not collected for Ray runs.`,
        findingId: "",
        subject: { kind: MlSubjectKind.RUN, id: run.id ?? "", label: run.name ?? "" },
      },
    ],
    stepBreakdown: [],
    keyNumbers: [],
    findingIds: [],
    modelVersionIds: [],
    insights: [],
    layerStats: [],
    hooks: [],
    spares: [],
  };
}
