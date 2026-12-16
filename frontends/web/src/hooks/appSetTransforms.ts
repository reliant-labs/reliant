// Copyright (c) 2026 Reliant Labs

/**
 * A set's telemetry answers in the one-app shapes (appSet.tsx): each item's
 * environment id is the set's merged one (what the roster holds), and a name
 * two members both use is shown as `app/name`. The owning app comes from the
 * member environment id the server answered with, so it is read before the
 * id is replaced.
 */

import type { AlertInstance } from "@/services/controlPlane/observability/alertingTypes";
import type { ListWorkloadsResult, ServiceHealth, ServiceOverview, WorkloadDetail } from "@/services/controlPlane/observability/types";

import { appOfEnvId, canonicalEnvId, collidingNames, qualify, type AppSetValue } from "./appSet";

/** The group-by key a set's service overview is split by, so each row has one owner. */
export const ENV_ID_KEY = "reliant.env.id";

/** The group-by keys a set reads a service overview with: the caller's, and the env id when it fits (at most 3). */
export function setGroupBy(groupBy: readonly string[]): string[] {
  return groupBy.includes(ENV_ID_KEY) || groupBy.length >= 3 ? [...groupBy] : [...groupBy, ENV_ID_KEY];
}

/**
 * A set's workloads: each member's, named as the set names them. An item of
 * an environment the set does not (yet) know is left out: until the members'
 * environments are read, whose it is — and so its name — is not known, and
 * two members' `api` would be two rows of one name.
 */
export function setWorkloads(set: AppSetValue, raw: ListWorkloadsResult): ListWorkloadsResult {
  const appOf = (envId: string) => appOfEnvId(set, envId);
  const result = { ...raw, workloads: raw.workloads.filter((w) => appOf(w.envId)), jobs: raw.jobs.filter((j) => appOf(j.envId)) };
  const local = collidingNames(
    [...result.workloads.map((w) => ({ envId: w.envId, name: w.workload })), ...result.jobs.map((j) => ({ envId: j.envId, name: j.workload }))],
    (item) => appOf(item.envId),
    (item) => item.name,
  );
  return {
    ...result,
    workloads: result.workloads.map((w) => {
      const app = appOf(w.envId);
      return {
        ...w,
        workload: qualify(set, "workloads", app, w.workload, local),
        releaseVersion: qualify(set, "versions", app, w.releaseVersion),
        envId: canonicalEnvId(set, w.envId),
      };
    }),
    jobs: result.jobs.map((j) => {
      const app = appOf(j.envId);
      const workload = qualify(set, "workloads", app, j.workload, local);
      return {
        ...j,
        workload,
        name: workload === j.workload ? j.name : `${app}/${j.name}`,
        releaseVersion: qualify(set, "versions", app, j.releaseVersion),
        envId: canonicalEnvId(set, j.envId),
      };
    }),
  };
}

/**
 * A set's service overview: each row's name as the set shows it (its owner
 * from the env id group the set added), that group dropped unless the caller
 * asked for it (then the merged env's id), and rows left with the same name
 * and group added up.
 */
export function setServiceOverview(set: AppSetValue, overview: ServiceOverview, callerGroupBy: readonly string[]): ServiceOverview {
  const keepEnvId = callerGroupBy.includes(ENV_ID_KEY);
  const appOf = (row: ServiceHealth) => (row.group[ENV_ID_KEY] ? appOfEnvId(set, row.group[ENV_ID_KEY]) : undefined);
  // A row of an environment the set does not (yet) know is left out, as in setWorkloads.
  const known = overview.services.filter((row) => !row.group[ENV_ID_KEY] || appOf(row));
  const local = collidingNames(known, appOf, (row) => row.name);
  const rows = known.map((row) => {
    const app = appOf(row);
    const group = { ...row.group };
    if (keepEnvId && group[ENV_ID_KEY]) group[ENV_ID_KEY] = canonicalEnvId(set, group[ENV_ID_KEY]);
    else delete group[ENV_ID_KEY];
    return { ...row, name: qualify(set, "workloads", app, row.name, local), group };
  });
  const byKey = new Map<string, ServiceHealth>();
  for (const row of rows) {
    const key = `${row.name}\u0000${JSON.stringify(Object.entries(row.group).sort())}`;
    const seen = byKey.get(key);
    byKey.set(key, seen ? addHealth(seen, row) : row);
  }
  return { ...overview, services: [...byKey.values()] };
}

/** Two rows of one service (one per member env) as one: counts and rates added, latencies the worse. */
function addHealth(a: ServiceHealth, b: ServiceHealth): ServiceHealth {
  const sum = (x: readonly (number | null)[], y: readonly (number | null)[]) => x.map((v, i) => (v === null && (y[i] ?? null) === null ? null : (v ?? 0) + (y[i] ?? 0)));
  const requestTrend = sum(a.requestTrend, b.requestTrend);
  const errorTrend = sum(a.errorTrend, b.errorTrend);
  const requestCount = a.requestCount + b.requestCount;
  const errorCount = a.errorCount + b.errorCount;
  return {
    ...a,
    requestCount,
    requestRate: a.requestRate + b.requestRate,
    errorCount,
    errorRate: requestCount ? errorCount / requestCount : 0,
    p50Ms: Math.max(a.p50Ms, b.p50Ms),
    p95Ms: Math.max(a.p95Ms, b.p95Ms),
    p99Ms: Math.max(a.p99Ms, b.p99Ms),
    errorLogCount: a.errorLogCount + b.errorLogCount,
    requestTrend,
    errorTrend,
    rateSeries: sum(a.rateSeries, b.rateSeries),
    errorRateSeries: requestTrend.map((v, i) => (v ? (errorTrend[i] ?? 0) / v : null)),
  };
}

/** One workload's detail over a set: every env id the roster's (merged), so a chart filtered by the roster's env finds its series. */
export function setWorkloadDetail(set: AppSetValue, detail: WorkloadDetail): WorkloadDetail {
  const env = <T extends { envId: string }>(item: T): T => ({ ...item, envId: canonicalEnvId(set, item.envId) });
  return {
    ...detail,
    series: detail.series.map(env),
    events: detail.events.map(env),
    imageChanges: detail.imageChanges.map(env),
    versionChanges: detail.versionChanges.map(env),
    workloads: detail.workloads.map(env),
  };
}

/** The org's alerts with a set's member env ids as its merged ones (what the roster holds). */
export function setAlerts(set: AppSetValue, alerts: AlertInstance[]): AlertInstance[] {
  return alerts.map((alert) => (set.appOfEnv.has(alert.envId) ? { ...alert, envId: canonicalEnvId(set, alert.envId) } : alert));
}
