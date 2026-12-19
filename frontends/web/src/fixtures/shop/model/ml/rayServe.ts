// Copyright (c) 2026 Reliant Labs

/**
 * The ML fixture world's Ray Serve services, shaped as control-plane derives
 * them (internal/mlserving ray.go, existing fields only): a KubeRay
 * RayService is an OBSERVED inference service, id
 * "ray:<cluster>/<namespace>/<name>", project its namespace, runtime "Ray
 * Serve", no model, env, promotion or verdict. Its revisions are its Ray
 * clusters, "<service id>/<RayCluster>", the active one first (all the
 * traffic) and, during an upgrade, the pending one (none); their config facts
 * carry the role, the RayCluster, the Ray version, the head, the workers, each
 * Serve application's status and, on the first, the service's state. Its SLIs
 * are Ray Serve's own HTTP metrics: requests/s, e2e p95 and the error ratio;
 * Ray Serve reports no TTFT, ITL, queue, tokens or KV cache (NaN), and
 * nothing measures its replicas, GPUs, SLO or cost.
 *
 *   - intent-router: healthy, on one Ray cluster with two CPU workers.
 *   - doc-embed: mid-upgrade from v0.9.1 to v0.9.2 — the new Ray cluster's
 *     head is not ready yet, so the old one still serves every request.
 */

import type { DescMessage, MessageInitShape } from "@bufbuild/protobuf";

import type { GetMlInferenceServiceResponseSchema, MlInferenceServiceSchema, MlRevisionSchema } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { at, CLUSTERS, HOUR, MINUTE, ML_PROJECT, RAY_VERSION } from "./world";

type Init<S extends DescMessage> = MessageInitShape<S>;
type Now = () => number;

/** The runtime control-plane names a Ray Serve service with. */
export const RAY_SERVE_RUNTIME = "Ray Serve";

const CLUSTER = CLUSTERS.serve.id;
const rayServiceId = (name: string) => `ray:${CLUSTER}/${ML_PROJECT}/${name}`;

interface RayRevisionDef {
  cluster: string;
  role: "active" | "pending";
  release: string;
  createdAgo: number;
  headReady: boolean;
  workers: [ready: number, desired: number];
  apps: [name: string, status: string, deployments: [string, string][]][];
}

interface RayServiceDef {
  name: string;
  state: "running" | "upgrading";
  reason: string;
  release: string;
  createdAgo: number;
  serveEndpoints: number;
  rps: number;
  e2eP95Ms: number;
  errorRatio: number;
  revisions: RayRevisionDef[];
}

export const RAY_SERVE: Readonly<Record<"router" | "embed", RayServiceDef>> = {
  router: {
    name: "intent-router",
    state: "running",
    reason: "NonZeroServeEndpoints",
    release: "v1.4.0",
    createdAgo: 9 * 24 * HOUR,
    serveEndpoints: 3,
    rps: 38.2,
    e2eP95Ms: 42,
    errorRatio: 0.0012,
    revisions: [
      {
        cluster: "intent-router-k2m8q",
        role: "active",
        release: "v1.4.0",
        createdAgo: 2 * 24 * HOUR,
        headReady: true,
        workers: [2, 2],
        apps: [["router", "RUNNING", [["Classifier", "HEALTHY"], ["Router", "HEALTHY"]]]],
      },
    ],
  },
  embed: {
    name: "doc-embed",
    state: "upgrading",
    reason: "BothActivePendingClustersExist",
    release: "v0.9.2",
    createdAgo: 20 * 24 * HOUR,
    serveEndpoints: 3,
    rps: 12.5,
    e2eP95Ms: 180,
    errorRatio: 0.004,
    revisions: [
      {
        cluster: "doc-embed-7xq2w",
        role: "active",
        release: "v0.9.1",
        createdAgo: 6 * 24 * HOUR,
        headReady: true,
        workers: [2, 2],
        apps: [["embed", "RUNNING", [["Embedder", "HEALTHY"]]]],
      },
      {
        cluster: "doc-embed-c4n9d",
        role: "pending",
        release: "v0.9.2",
        createdAgo: 4 * MINUTE,
        headReady: false,
        workers: [0, 2],
        apps: [],
      },
    ],
  },
};

const DEFS: readonly RayServiceDef[] = [RAY_SERVE.router, RAY_SERVE.embed];

/** The ids of the Ray Serve services. */
export const RAY_SERVE_IDS = { router: rayServiceId(RAY_SERVE.router.name), embed: rayServiceId(RAY_SERVE.embed.name) } as const;

function serviceMessage(def: RayServiceDef): Init<typeof MlInferenceServiceSchema> {
  const id = rayServiceId(def.name);
  return {
    id,
    name: def.name,
    project: ML_PROJECT,
    clusterId: CLUSTER,
    revisionId: `${id}/${def.revisions[0].cluster}`,
    release: def.release,
    runtime: RAY_SERVE_RUNTIME,
    rps: def.rps,
    ttftP95Ms: NaN,
    itlP95Ms: NaN,
    e2eP95Ms: def.e2eP95Ms,
    queueP95Ms: NaN,
    errorRatio: def.errorRatio,
    sloAttainment: NaN,
    sloTarget: NaN,
    kvCacheRatio: NaN,
    busyRatio: NaN,
    tokensPerSecond: NaN,
    usdPerMillionTokens: NaN,
  };
}

function revisionMessage(def: RayServiceDef, rev: RayRevisionDef, first: boolean, now: Now): Init<typeof MlRevisionSchema> {
  const config = [
    { label: "Role", value: rev.role },
    { label: "RayCluster", value: rev.cluster },
    { label: "Ray version", value: RAY_VERSION },
    { label: "Head", value: rev.headReady ? "ready" : "not ready" },
    { label: "Workers", value: `${rev.workers[0]}/${rev.workers[1]}` },
    ...rev.apps.map(([name, status, deps]) => ({ label: `Serve app ${name}`, value: `${status} · ${deps.map(([d, s]) => `${d} ${s}`).join(", ")}` })),
    ...(first
      ? [
          { label: "Service state", value: def.state },
          { label: "Service state reason", value: def.reason },
          { label: "Serve endpoints", value: String(def.serveEndpoints) },
        ]
      : []),
  ];
  return {
    id: `${rayServiceId(def.name)}/${rev.cluster}`,
    release: rev.release,
    runtime: RAY_SERVE_RUNTIME,
    config,
    startedAt: at(-rev.createdAgo, now),
    trafficShare: rev.role === "active" ? 1 : 0,
  };
}

/** ListMlInferenceServices' Ray Serve rows, by id. */
export function rayServeServices(): Init<typeof MlInferenceServiceSchema>[] {
  return DEFS.map(serviceMessage);
}

/** A Ray Serve service's GetMlInferenceService, or undefined for another id. */
export function rayServeDetail(id: string, now: Now): Init<typeof GetMlInferenceServiceResponseSchema> | undefined {
  const def = DEFS.find((d) => rayServiceId(d.name) === id);
  if (!def) return undefined;
  return {
    service: serviceMessage(def),
    revisions: def.revisions.map((r, i) => revisionMessage(def, r, i === 0, now)),
    replicas: [],
    coldStartReplicas: [],
    finishReasons: [],
    adapters: [],
    onlineEvals: [],
    findingIds: [],
  };
}
