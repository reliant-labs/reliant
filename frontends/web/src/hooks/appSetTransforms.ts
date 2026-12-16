// Copyright (c) 2026 Reliant Labs

/**
 * A set's telemetry answers in the one-app shapes (appSet.tsx): each item's
 * environment id is the set's merged one (what the roster holds), and a name
 * two members both use is shown as `app/name`. The owning app comes from the
 * member environment id the server answered with, so it is read before the
 * id is replaced.
 */

import type { AlertInstance } from "@/services/controlPlane/observability/alertingTypes";
import type { Issue } from "@/services/controlPlane/observability/issuesTypes";
import type { RumScope } from "@/services/controlPlane/observability/rumTypes";
import type {
  ListWorkloadsResult,
  LogRecord,
  ServiceHealth,
  ServiceOverview,
  ServiceSignals,
  ServiceSignalsResult,
  Span,
  TraceRed,
  TraceRedGroup,
  TraceSummary,
  WorkloadDetail,
} from "@/services/controlPlane/observability/types";

import { appOfEnvId, canonicalEnvId, collidingNames, expandEnvIds, ownerOf, qualify, type AppSetValue } from "./appSet";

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
  return alerts.map((alert) => {
    const app = set.appOfEnv.get(alert.envId);
    return app ? { ...alert, envId: canonicalEnvId(set, alert.envId), app } : alert;
  });
}

// ── Reads that name one service, and their rows ────────────────────────────

/** The fields of a read's scope a set narrows to one member. */
interface MemberScoped {
  projectId?: string;
  projectIds?: string[];
  envIds: string[];
}

/**
 * `scope` (already the set's: every member, the merged envs expanded) as
 * `app` alone reads it: that member's project and its own environments.
 * Null when the scope names environments and none of them is the member's
 * (it has nothing to say).
 */
export function memberScope<S extends MemberScoped>(set: AppSetValue, scope: S, app: string): S | null {
  const envIds = scope.envIds.filter((id) => appOfEnvId(set, id) === app);
  if (scope.envIds.length > 0 && envIds.length === 0) return null;
  const next: S = { ...scope, projectIds: [app], envIds };
  delete next.projectId;
  return next;
}

/**
 * The read a picked service makes over a set: the services the picker shows
 * (`app/name` on a collision) as the names their apps know, and, when they
 * are all one member's, the scope narrowed to that member. `owner` is that
 * member, or null (several, or the set cannot tell).
 */
export function ownedRead<S extends MemberScoped>(set: AppSetValue, scope: S, shown: readonly string[]): { scope: S; services: string[]; owner: string | null } {
  const owners = shown.map((name) => ownerOf(set, "workloads", name));
  const apps = [...new Set(owners.map((owner) => owner.app))];
  const owner = owners.length > 0 && apps.length === 1 && apps[0] ? apps[0] : null;
  if (!owner) return { scope, services: owners.map((o) => o.name), owner };
  // A member with none of the scope's environments is still read alone: it answers nothing, never another member's.
  const alone: S = memberScope(set, scope, owner) ?? { ...scope, projectIds: [owner] };
  delete alone.projectId;
  return { scope: alone, services: owners.map((o) => o.name), owner };
}

/** Whether two members of the set use one workload name (so a name with no owner would be ambiguous). */
export function hasNameCollisions(set: AppSetValue): boolean {
  for (const apps of set.naming.workloads.values()) if (apps.size > 1) return true;
  return false;
}

/**
 * A RumService scope over a set: the members' environments named (RumScope
 * carries no project list on the wire), and a picked service (`services`, as
 * the set shows it) its member's environments alone, by the name it knows.
 */
export function setRumScope(set: AppSetValue | null, scope: RumScope): RumScope {
  if (!set) return scope;
  const focus = scope.projectId === set.focus;
  const merged = scope.envIds.some((id) => set.membersOfEnv.has(id));
  if (!focus && !merged) return scope;
  let envIds = scope.envIds.length > 0 ? expandEnvIds(set, scope.envIds) : focus ? [...set.appOfEnv.keys()] : scope.envIds;
  let services = scope.services;
  if (services?.length) {
    const owners = services.map((name) => ownerOf(set, "workloads", name));
    const apps = new Set(owners.map((owner) => owner.app));
    const [only] = apps;
    if (apps.size === 1 && only) envIds = envIds.filter((id) => appOfEnvId(set, id) === only);
    services = owners.map((owner) => owner.name);
  }
  return { ...scope, projectId: focus ? undefined : scope.projectId, envIds, ...(services ? { services } : {}) };
}

/** Log records over a set: each record's service as the set names it (`envIds[i]` is record i's member env). */
export function setLogRecords(set: AppSetValue, records: readonly LogRecord[], envIds: readonly string[]): LogRecord[] {
  const appOf = (i: number) => appOfEnvId(set, envIds[i] ?? "");
  const local = collidingNames(records.map((record, i) => ({ record, i })), ({ i }) => appOf(i), ({ record }) => record.service);
  return records.map((record, i) => ({ ...record, service: qualify(set, "workloads", appOf(i), record.service, local) }));
}

/** A trace summary of `app` as the set names its services (`local`: names other members' rows use too). */
export function setTraceSummary(set: AppSetValue, app: string, trace: TraceSummary, local?: ReadonlySet<string>): TraceSummary {
  const name = (service: string) => qualify(set, "workloads", app, service, local);
  return {
    ...trace,
    rootService: trace.rootService && name(trace.rootService),
    services: trace.services.map(name),
    backendBuilds: trace.backendBuilds.map((build) => ({ ...build, service: name(build.service) })),
  };
}

/** Several members' trace stats as one: counts and rates added, percentiles the worst. */
export function addTraceRed(reds: readonly TraceRed[]): TraceRed | null {
  if (reds.length === 0) return null;
  const traceCount = reds.reduce((sum, red) => sum + red.traceCount, 0);
  const errorTraceCount = reds.reduce((sum, red) => sum + red.errorTraceCount, 0);
  return {
    traceCount,
    errorTraceCount,
    ratePerSecond: reds.reduce((sum, red) => sum + red.ratePerSecond, 0),
    errorRate: traceCount ? errorTraceCount / traceCount : 0,
    p50Ms: Math.max(...reds.map((red) => red.p50Ms)),
    p95Ms: Math.max(...reds.map((red) => red.p95Ms)),
    p99Ms: Math.max(...reds.map((red) => red.p99Ms)),
  };
}

/** Several members' grouped trace stats as one list: a group they share is one row. */
export function addTraceRedGroups(groups: readonly TraceRedGroup[]): TraceRedGroup[] {
  const byKey = new Map<string, TraceRedGroup[]>();
  for (const group of groups) {
    const key = JSON.stringify(Object.entries(group.group).sort());
    byKey.set(key, [...(byKey.get(key) ?? []), group]);
  }
  return [...byKey.values()].map((same) => ({ group: same[0]!.group, red: addTraceRed(same.map((g) => g.red))! }));
}

/** A trace's spans over a set: each span's service as the set names it (its member from the `reliant.env.id` it carries). */
export function setSpans(set: AppSetValue, spans: readonly Span[]): Span[] {
  const appOf = (span: Span) => appOfEnvId(set, span.resource["reliant.env.id"] ?? "");
  const local = collidingNames(spans, appOf, (span) => span.service);
  return spans.map((span) => ({ ...span, service: qualify(set, "workloads", appOf(span), span.service, local) }));
}

/** An issue over a set: its service as the set names it. */
export function setIssue(set: AppSetValue, issue: Issue): Issue {
  return { ...issue, service: qualify(set, "workloads", appOfEnvId(set, issue.envId), issue.service) };
}

/**
 * Each member's service signals as one answer: a service two members both
 * send from is two rows, each named `app/name`, as the set names them.
 */
export function mergeServiceSignals(set: AppSetValue, results: readonly { app: string; data: ServiceSignalsResult }[]): ServiceSignalsResult {
  const tagged = results.flatMap(({ app, data }) => data.services.map((service) => ({ app, service })));
  const local = collidingNames(tagged, (row) => row.app, (row) => row.service.service);
  return {
    services: tagged.map(({ app, service }): ServiceSignals => ({ ...service, service: qualify(set, "workloads", app, service.service, local) })),
    truncated: results.some(({ data }) => data.truncated),
  };
}
