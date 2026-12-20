// Copyright (c) 2025 Reliant Labs

/**
 * control-plane `controlplane.v1.DeliveryInsightsService`, mapped into the
 * console's model (./deliveryTypes.ts). The only file that knows its wire shape.
 *
 * The server checks membership of `org_id` first (PermissionDenied for a
 * non-member), then that every env id is a live environment of that org — and
 * of the project when one is set — with one PermissionDenied for "missing",
 * "deleted" and "another org's" alike.
 */

import type { Transport } from "@connectrpc/connect";
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { DurationSchema, type Duration } from "@bufbuild/protobuf/wkt";

import {
  DeliveryBucket as WireBucket,
  DeliveryChangeKind as WireChangeKind,
  DeliveryChangeStageKind as WireStageKind,
  DeliveryGroupBy as WireGroupBy,
  DeliveryInsightsService,
  type DeliveryChange as WireDeliveryChange,
  type DoraPoint as WireDoraPoint,
  type GetDeliveryTrendRequestSchema,
  type GetDeliveryTrendResponse,
  type GetDoraMetricsRequestSchema,
  type GetDoraMetricsResponse,
  type ListDeliveryChangesRequestSchema,
  type ListDeliveryChangesResponse,
  type ListReleasesRequestSchema,
  type ListReleasesResponse,
  type ReleaseMarker as WirePromotion,
} from "@/gen/controlplane/services/delivery_insights/v1/delivery_insights_pb";
import {
  ObservabilityService,
  ReleaseFindingCode as WireFindingCode,
  ReleaseVerdict as WireVerdict,
  type GetReleaseHealthRequestSchema,
  type GetReleaseHealthResponse,
  type ServiceWindowStats as WireWindowStats,
  type TimeRange as WireTimeRange,
} from "@/gen/controlplane/services/observability/v1/observability_pb";

import { getControlPlaneClient } from "../client";
import { obsCall } from "./obsInterceptors";
import { msOf, relativeWindow, wireTimeRange, type ObsWindow } from "./api";
import {
  RELEASES_LIMIT,
  type DeliveryBucket,
  type DeliveryChange,
  type DeliveryChangeKind,
  type DeliveryChangesPage,
  type DeliveryGroupBy,
  type DeliveryScope,
  type DeliveryStageKind,
  type DeliveryTrend,
  type DoraMetrics,
  type DoraPoint,
  type Promotion,
  type PromotionList,
  type ReleaseFindingCode,
  type ReleaseHealth,
  type ReleaseHealthRequest,
  type ReleaseVerdict,
  type ServiceWindowStats,
  type TimeToRestore,
} from "./deliveryTypes";
import { countOf, mapIssue } from "./issuesApi";
import type { TimeWindow } from "./types";

function client(transport?: Transport) {
  return getControlPlaneClient(DeliveryInsightsService, transport);
}

/** A Duration as milliseconds; an unset one (no value to report) as null. */
export function durationMs(d: Duration | undefined): number | null {
  if (!d) return null;
  return Number(d.seconds) * 1000 + d.nanos / 1e6;
}

/**
 * The DeliveryScope on the wire. Only the shared fields: services and filters
 * are reserved there. The window is absolute, or relative to the server's
 * clock (DeliveryTimeRange.relative, control-plane#3500).
 */
export function wireDeliveryScope(s: DeliveryScope, window: ObsWindow | undefined) {
  // project_ids is "not with project_id": one project wins over several.
  const several = !s.projectId && s.projectIds?.length ? { projectIds: [...new Set(s.projectIds)].sort() } : {};
  return {
    orgId: s.orgId,
    projectId: s.projectId || undefined,
    envIds: s.envIds,
    ...several,
    timeRange: window ? wireTimeRange(window) : undefined,
  };
}

function mapPromotion(p: WirePromotion): Promotion {
  return {
    promotionId: p.promotionId,
    envId: p.environmentId,
    envName: p.environmentName,
    releaseId: p.releaseId,
    version: p.version,
    gitCommit: p.gitCommit,
    gitTag: p.gitTag,
    promotedAtMs: msOf(p.promotedAt),
    promotedBy: p.promotedBy,
    promotedByUserId: p.promotedByUserId,
    kind: p.kind,
  };
}

/** Promotions in `window` (required by the server), oldest first; the newest `limit` when there are more. */
export function releasesRequest(req: DeliveryScope & { window: ObsWindow; limit?: number }): MessageInitShape<typeof ListReleasesRequestSchema> {
  return {
    scope: wireDeliveryScope(req, req.window),
    limit: Math.min(req.limit ?? RELEASES_LIMIT.default, RELEASES_LIMIT.max),
  };
}

export function toPromotionList(res: ListReleasesResponse): PromotionList {
  return { promotions: res.releases.map(mapPromotion), truncated: res.truncated };
}

export async function listReleases(req: DeliveryScope & { window: TimeWindow; limit?: number }, transport?: Transport): Promise<PromotionList> {
  return toPromotionList(await client(transport).listReleases(releasesRequest(req)));
}

/**
 * DORA over `window` (the server's default, the last 30 days, when absent),
 * with a deployment counted as failed when rolled back within
 * `failureWindowHours` (0: the server's 24).
 */
export function doraMetricsRequest(req: DeliveryScope & { window?: ObsWindow; failureWindowHours?: number }): MessageInitShape<typeof GetDoraMetricsRequestSchema> {
  return {
    scope: wireDeliveryScope(req, req.window),
    failureWindowHours: req.failureWindowHours ?? 0,
  };
}

export async function getDoraMetrics(req: DeliveryScope & { window?: TimeWindow; failureWindowHours?: number }, transport?: Transport): Promise<DoraMetrics> {
  return toDoraMetrics(await client(transport).getDoraMetrics(doraMetricsRequest(req)));
}

export function toDoraMetrics(res: GetDoraMetricsResponse): DoraMetrics {
  const df = res.deploymentFrequency;
  const lt = res.leadTime;
  const cfr = res.changeFailureRate;
  const ttr = res.timeToRestore;
  const restore = (t: typeof ttr): TimeToRestore => ({
    definition: t?.definition ?? "",
    source: t?.source ?? "",
    failures: t?.failures ?? 0,
    medianMs: durationMs(t?.median),
    meanMs: durationMs(t?.mean),
    ongoing: t?.ongoing ?? 0,
  });
  return {
    windowStartMs: msOf(res.windowStart),
    windowEndMs: msOf(res.windowEnd),
    failureWindowHours: res.failureWindowHours,
    environmentCount: res.environmentCount,
    deploymentFrequency: {
      definition: df?.definition ?? "",
      deployments: df?.deployments ?? 0,
      perDay: df?.perDay ?? 0,
      rollbacks: df?.rollbacks ?? 0,
      reapplies: df?.reapplies ?? 0,
    },
    leadTime: {
      definition: lt?.definition ?? "",
      measuredChanges: lt?.measuredChanges ?? 0,
      unknownChanges: lt?.unknownChanges ?? 0,
      unknownReleases: lt?.unknownReleases ?? 0,
      medianMs: durationMs(lt?.median),
      meanMs: durationMs(lt?.mean),
    },
    changeFailureRate: {
      definition: cfr?.definition ?? "",
      changes: cfr?.changes ?? 0,
      failedChanges: cfr?.failedChanges ?? 0,
      rate: cfr?.rate ?? null,
    },
    timeToRestore: restore(ttr),
    // Unset is "no figure", not zero incidents: only a present message is mapped.
    alertTimeToRestore: res.alertTimeToRestore ? restore(res.alertTimeToRestore) : null,
  };
}

// ── The trend ────────────────────────────────────────────────────────────────

const WIRE_BUCKET: Record<DeliveryBucket, WireBucket> = { day: WireBucket.DAY, week: WireBucket.WEEK };
const WIRE_GROUP_BY: Record<DeliveryGroupBy, WireGroupBy> = {
  none: WireGroupBy.UNSPECIFIED,
  environment: WireGroupBy.ENVIRONMENT,
  workload: WireGroupBy.WORKLOAD,
};

export interface DeliveryTrendRequest extends DeliveryScope {
  /** Absent: the server's default, the last 30 days. */
  window?: ObsWindow;
  /** Absent: the server picks (day up to 92 days, week beyond). */
  bucket?: DeliveryBucket;
  groupBy: DeliveryGroupBy;
  /** Narrows the figures to these workloads (each measured on its own). */
  workloads?: string[];
  /** 0 or absent: the server's 24. */
  failureWindowHours?: number;
}

/** The DORA figures bucketed by day or week, as one series or one per environment or workload. */
export function deliveryTrendRequest(req: DeliveryTrendRequest): MessageInitShape<typeof GetDeliveryTrendRequestSchema> {
  return {
    scope: wireDeliveryScope(req, req.window),
    bucket: req.bucket ? WIRE_BUCKET[req.bucket] : WireBucket.UNSPECIFIED,
    groupBy: WIRE_GROUP_BY[req.groupBy],
    workloads: req.workloads?.length ? [...new Set(req.workloads)].sort() : [],
    failureWindowHours: req.failureWindowHours ?? 0,
  };
}

function mapDoraPoint(p: WireDoraPoint | undefined): DoraPoint {
  return {
    startMs: msOf(p?.start),
    endMs: msOf(p?.end),
    deployments: p?.deployments ?? 0,
    rollbacks: p?.rollbacks ?? 0,
    reapplies: p?.reapplies ?? 0,
    failedChanges: p?.failedChanges ?? 0,
    // Unset is "no deployments", not a 0% rate.
    changeFailureRate: p?.changeFailureRate ?? null,
    leadTimeMeasured: p?.leadTimeMeasured ?? 0,
    leadTimeUnknown: p?.leadTimeUnknown ?? 0,
    leadTimeMedianMs: durationMs(p?.leadTimeMedian),
    timeToRestoreMedianMs: durationMs(p?.timeToRestoreMedian),
  };
}

const BUCKET_OF: Record<WireBucket, DeliveryBucket> = { [WireBucket.UNSPECIFIED]: "day", [WireBucket.DAY]: "day", [WireBucket.WEEK]: "week" };
const GROUP_BY_OF: Record<WireGroupBy, DeliveryGroupBy> = {
  [WireGroupBy.UNSPECIFIED]: "none",
  [WireGroupBy.ENVIRONMENT]: "environment",
  [WireGroupBy.WORKLOAD]: "workload",
};

export function toDeliveryTrend(res: GetDeliveryTrendResponse): DeliveryTrend {
  const d = res.definitions;
  return {
    windowStartMs: msOf(res.windowStart),
    windowEndMs: msOf(res.windowEnd),
    bucket: BUCKET_OF[res.bucket] ?? "day",
    groupBy: GROUP_BY_OF[res.groupBy] ?? "none",
    failureWindowHours: res.failureWindowHours,
    series: res.series.map((s) => ({
      groupKey: s.groupKey,
      label: s.label || s.groupKey,
      project: s.project,
      points: s.points.map(mapDoraPoint),
      total: mapDoraPoint(s.total),
      failureDefinition: s.failureDefinition || d?.changeFailureRate || "",
    })),
    truncated: res.truncated,
    definitions: {
      deploymentFrequency: d?.deploymentFrequency ?? "",
      leadTime: d?.leadTime ?? "",
      changeFailureRate: d?.changeFailureRate ?? "",
      timeToRestore: d?.timeToRestore ?? "",
      workloads: d?.workloads ?? "",
    },
  };
}

// ── The value stream ─────────────────────────────────────────────────────────

/** ListDeliveryChanges' page size: 50 by default, at most 200. */
export const DELIVERY_CHANGES_PAGE = { default: 50, max: 200 } as const;

export interface DeliveryChangesRequest extends DeliveryScope {
  /** Releases cut in this window; absent: the server's default, the last 30 days. */
  window?: ObsWindow;
  pageSize?: number;
  /** 0 or absent: the server's 24. */
  failureWindowHours?: number;
}

/** The first page's request; the infinite read adds each next page's token. */
export function deliveryChangesRequest(req: DeliveryChangesRequest): MessageInitShape<typeof ListDeliveryChangesRequestSchema> {
  return {
    scope: wireDeliveryScope(req, req.window),
    pageSize: Math.min(req.pageSize ?? DELIVERY_CHANGES_PAGE.default, DELIVERY_CHANGES_PAGE.max),
    failureWindowHours: req.failureWindowHours ?? 0,
  };
}

const CHANGE_KIND_OF: Record<WireChangeKind, DeliveryChangeKind> = {
  [WireChangeKind.UNSPECIFIED]: "unknown",
  [WireChangeKind.PULL_REQUEST]: "pull_request",
  [WireChangeKind.COMMIT]: "commit",
  [WireChangeKind.RELEASE]: "release",
};

const STAGE_KIND_OF: Record<WireStageKind, DeliveryStageKind> = {
  [WireStageKind.UNSPECIFIED]: "unknown",
  [WireStageKind.COMMITTED]: "committed",
  [WireStageKind.RELEASE_CUT]: "release_cut",
  [WireStageKind.PROMOTED]: "promoted",
  [WireStageKind.VERIFIED]: "verified",
  [WireStageKind.REGRESSED]: "regressed",
  [WireStageKind.ROLLED_BACK]: "rolled_back",
  [WireStageKind.ALERT_FIRED]: "alert_fired",
};

function mapChange(c: WireDeliveryChange): DeliveryChange {
  return {
    id: c.id,
    // A kind a newer server adds reads as unknown, never as a pull request.
    kind: CHANGE_KIND_OF[c.kind] ?? "unknown",
    prNumber: c.prNumber,
    repository: c.repository,
    title: c.title,
    author: c.author,
    commits: c.commits.map((k) => ({ sha: k.sha, subject: k.subject, author: k.author, timeMs: k.time ? msOf(k.time) : null })),
    project: c.project,
    releaseId: c.releaseId,
    releaseVersion: c.releaseVersion,
    stages: c.stages.map((s) => ({
      kind: STAGE_KIND_OF[s.kind] ?? "unknown",
      atMs: s.at ? msOf(s.at) : null,
      envId: s.environmentId,
      envName: s.environmentName,
      releaseVersion: s.releaseVersion,
      promotionId: s.promotionId,
      targets: [...s.targets],
      alertRule: s.alertRule,
      countsAsFailure: s.countsAsFailure,
    })),
    failed: c.failed,
  };
}

export function toDeliveryChangesPage(res: ListDeliveryChangesResponse): DeliveryChangesPage {
  return { changes: res.changes.map(mapChange), nextPageToken: res.nextPageToken, definition: res.definition, failureDefinitions: { ...res.failureDefinitions } };
}

// ── Release health ───────────────────────────────────────────────────────────

const VERDICT_OF: Record<WireVerdict, ReleaseVerdict> = {
  [WireVerdict.UNSPECIFIED]: "unknown",
  [WireVerdict.PASS]: "pass",
  [WireVerdict.FAIL]: "fail",
  [WireVerdict.INCONCLUSIVE]: "inconclusive",
};

const FINDING_CODE_OF: Record<WireFindingCode, ReleaseFindingCode | null> = {
  [WireFindingCode.UNSPECIFIED]: null,
  [WireFindingCode.ERROR_RATE]: "error_rate",
  [WireFindingCode.LATENCY]: "latency",
  [WireFindingCode.NEW_ISSUE]: "new_issue",
  [WireFindingCode.REGRESSED_ISSUE]: "regressed_issue",
  [WireFindingCode.ALERT_FIRING]: "alert_firing",
  [WireFindingCode.WORKLOAD_RESTARTS]: "workload_restarts",
  // A frontend-only environment's browser findings: not in this console's vocabulary yet, so shown as
  // a newer server's code is (labelled "Finding", with the server's message), as before the re-vendor.
  [WireFindingCode.BROWSER_ERRORS]: null,
  [WireFindingCode.BROWSER_FAILED_REQUESTS]: null,
  [WireFindingCode.BROWSER_PAGE_LOAD]: null,
  [WireFindingCode.SEO_REGRESSED]: "seo_regressed",
  [WireFindingCode.A11Y_REGRESSED]: "a11y_regressed",
  // An inference service's findings (vLLM's scraped metrics): likewise not in this console's vocabulary yet.
  [WireFindingCode.INFERENCE_TTFT]: null,
  [WireFindingCode.INFERENCE_ITL]: null,
  [WireFindingCode.INFERENCE_E2E_LATENCY]: null,
  [WireFindingCode.INFERENCE_ERROR_RATE]: null,
  [WireFindingCode.INFERENCE_THROUGHPUT]: null,
  [WireFindingCode.INFERENCE_KV_CACHE]: null,
};

/** A wire finding code as this console names it; null for one it does not know (a newer server). */
export function findingCodeOf(code: number): ReleaseFindingCode | null {
  return (FINDING_CODE_OF as Record<number, ReleaseFindingCode | null>)[code] ?? null;
}

function windowOf(r: WireTimeRange | undefined): TimeWindow | null {
  return r?.start && r.end ? { startMs: msOf(r.start), endMs: msOf(r.end) } : null;
}

function statsOf(s: WireWindowStats | undefined): ServiceWindowStats | null {
  if (!s) return null;
  return { requests: countOf(s.requests), errorRate: s.errorRate, p50Ms: s.p50Ms, p95Ms: s.p95Ms, p99Ms: s.p99Ms };
}

function duration(ms: number): Duration {
  const seconds = Math.floor(ms / 1000);
  return create(DurationSchema, { seconds: BigInt(seconds), nanos: Math.round((ms - seconds * 1000) * 1e6) });
}

export function mapReleaseHealth(res: GetReleaseHealthResponse): ReleaseHealth {
  const p = res.promotion;
  return {
    promotion: p
      ? { promotionId: p.id, version: p.releaseVersion, gitCommit: p.gitCommit, promotedAtMs: msOf(p.promotedAt), previousVersion: p.previousReleaseVersion }
      : null,
    before: windowOf(res.before),
    after: windowOf(res.after),
    afterComplete: res.afterComplete,
    services: res.services.map((s) => ({ service: s.service, before: statsOf(s.before), after: statsOf(s.after), versionShare: s.versionShare })),
    newIssues: res.newIssues.map(mapIssue),
    regressedIssues: res.regressedIssues.map(mapIssue),
    firingAlerts: res.firingAlerts.map((a) => ({ rule: a.rule, fingerprint: a.fingerprint, firingAtMs: msOf(a.firingAt), labels: { ...a.labels } })),
    workloadFindings: res.workloadFindings.map((w) => ({ workload: w.workload, restarts: countOf(w.restarts), lastTerminatedReason: w.lastTerminatedReason })),
    verdict: VERDICT_OF[res.verdict] ?? "unknown",
    findings: res.findings.map((f) => ({
      code: findingCodeOf(f.code),
      service: f.service,
      value: f.value,
      threshold: f.threshold,
      policy: f.policy,
      message: f.message,
    })),
    thresholds: res.thresholds.map((t) => ({ name: t.name, value: t.value, source: t.source })),
    notEvaluated: [...res.notEvaluated],
  };
}

/**
 * The server's verdict on one promotion into one environment (the current one
 * when `promotionId` is absent). The scope must name exactly one environment;
 * the windows come from the promotion, so no real time range is sent.
 */
export function releaseHealthRequest(req: ReleaseHealthRequest): MessageInitShape<typeof GetReleaseHealthRequestSchema> {
  return {
    // time_range is required on every QueryScope and ignored here (the
    // promotion decides the windows): the last minute, relative to the
    // server's clock so the request (and its cache key) never moves, satisfies the validator.
    scope: { orgId: req.orgId, projectId: req.projectId || undefined, envIds: req.envIds, services: [], filters: [], timeRange: wireTimeRange(relativeWindow(60_000)) },
    subject: req.promotionId ? { case: "promotionId", value: req.promotionId } : { case: undefined },
    window: req.windowMs ? duration(req.windowMs) : undefined,
  };
}

export async function getReleaseHealth(req: ReleaseHealthRequest, options: { signal?: AbortSignal } = {}, transport?: Transport): Promise<ReleaseHealth> {
  return mapReleaseHealth(await getControlPlaneClient(ObservabilityService, transport).getReleaseHealth(releaseHealthRequest(req), obsCall(options)));
}
