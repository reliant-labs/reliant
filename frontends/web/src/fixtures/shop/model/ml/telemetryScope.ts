// Copyright (c) 2026 Reliant Labs

/**
 * Which telemetry reads are the ML world's, decided without its records:
 * ./telemetry.ts (the answers) and every domain behind it are a chunk of
 * their own, about half of the shop pack, which lazyMlTelemetry loads on the
 * first read that needs it. A page's first paint never waits for it.
 */

import type { ObservabilityApi } from "@/services/controlPlane/observability/ObservabilityApiContext";
import type { AttributeFilter, ObsScope } from "@/services/controlPlane/observability/types";
import { attrOfFilterKey, eventKindsOfQuery, ML_ATTR } from "@/services/controlPlane/ml/telemetry";

import { ALL_POOLS, CLUSTERS, SERVICES } from "./world";

const ML_ONLY_ATTRS: ReadonlySet<string> = new Set([ML_ATTR.gpu, ML_ATTR.queue, ML_ATTR.workload, ...Object.values(ML_ATTR).filter((a) => a.startsWith("ml."))]);
const ML_SERVICES: ReadonlySet<string> = new Set(Object.values(SERVICES).map((s) => s.id));
const ML_CLUSTERS: ReadonlySet<string> = new Set(Object.values(CLUSTERS).map((c) => c.id));
const ML_NODES: ReadonlySet<string> = new Set(ALL_POOLS.flatMap((p) => p.nodes as readonly string[]));

/** Whether a scope's filters name an ML subject (not one of shop's services or pods). */
function namesMl(filters: readonly AttributeFilter[]): boolean {
  return filters.some((f) => {
    const attr = attrOfFilterKey(f.key);
    if (ML_ONLY_ATTRS.has(attr)) return true;
    const v = f.value ?? "";
    return (attr === ML_ATTR.service && ML_SERVICES.has(v)) || (attr === ML_ATTR.cluster && ML_CLUSTERS.has(v)) || (attr === ML_ATTR.node && ML_NODES.has(v));
  });
}

export const readsMl = (req: Parameters<ObservabilityApi["queryPanel"]>[0]) => req.panel.signal === "metrics" && req.panel.series.some((s) => (s.field ?? "").startsWith("ml."));

export const isMlScope = (scope: ObsScope) => namesMl(scope.filters);

/**
 * withMlTelemetry (./telemetry.ts) over `base`, loaded on demand: a read that
 * is plainly shop's goes straight to `base`; an ML one, and the two that need
 * the ML records to decide (a trace by id, the org's alerts), wait for them.
 */
export function lazyMlTelemetry(base: ObservabilityApi, now: () => number): ObservabilityApi {
  let loaded: Promise<ObservabilityApi> | undefined;
  const ml = () => (loaded ??= import("./telemetry").then(({ withMlTelemetry }) => withMlTelemetry(base, now)));
  const scoped = (scope: ObsScope) => (isMlScope(scope) ? ml() : base);
  return {
    ...base,
    queryPanel: async (req, opts) => (await (readsMl(req) ? ml() : base)).queryPanel(req, opts),
    searchLogs: async (req, opts) => (await (eventKindsOfQuery(req.query) ? ml() : scoped(req))).searchLogs(req, opts),
    listTraces: async (req, opts) => (await scoped(req)).listTraces(req, opts),
    getTrace: async (req, opts) => (await ml()).getTrace(req, opts),
    getFlamegraph: async (req, opts) => (await scoped(req)).getFlamegraph(req, opts),
    getServiceOverview: async (req, opts) => (await scoped(req)).getServiceOverview(req, opts),
    getServiceSignals: async (req, opts) => (await scoped(req)).getServiceSignals(req, opts),
    listAlerts: async (orgId, envId, opts) => (await (envId ? base : ml())).listAlerts(orgId, envId, opts),
  };
}
