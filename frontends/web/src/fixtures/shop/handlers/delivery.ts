// Copyright (c) 2025 Reliant Labs

/**
 * The shop pack's DeliveryInsightsService: the release ledger the delivery
 * views chart and DORA over it — shop's story (model/delivery.ts) encoded on
 * the wire, so the console's real client
 * (services/controlPlane/observability/deliveryApi.ts) decodes it. Release
 * health is ObservabilityService's (handlers/observability.ts). A relative
 * window resolves against `clock` (the pack clock by default).
 */

import { mockService, type MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";

import {
  DeliveryBucket as WireBucket,
  DeliveryChangeKind as WireChangeKind,
  DeliveryChangeStageKind as WireStageKind,
  DeliveryGroupBy as WireGroupBy,
  DeliveryInsightsService,
} from "@/gen/controlplane/services/delivery_insights/v1/delivery_insights_pb";
import type { DeliveryChange, DeliveryChangeKind, DeliveryStageKind, DoraPoint, TimeToRestore } from "@/services/controlPlane/observability/deliveryTypes";
import type { ObservabilityApi } from "@/services/controlPlane/observability/ObservabilityApiContext";

import { shopChanges, shopTrend } from "../model/deliveryTrend";
import { createShopApi } from "../model/shopApi";
import { completed } from "./defaults";
import { demoNow } from "../shopStory";
import { durOpt, instantOf, ts, tsOpt, windowOf, type PackClock } from "./wire";

const wireRestore = (t: TimeToRestore) => ({
  definition: t.definition,
  source: t.source,
  failures: t.failures,
  median: durOpt(t.medianMs),
  mean: durOpt(t.meanMs),
  ongoing: t.ongoing,
});

const wirePoint = (p: DoraPoint) => ({
  start: ts(p.startMs),
  end: ts(p.endMs),
  deployments: p.deployments,
  rollbacks: p.rollbacks,
  reapplies: p.reapplies,
  failedChanges: p.failedChanges,
  changeFailureRate: p.changeFailureRate ?? undefined,
  leadTimeMeasured: p.leadTimeMeasured,
  leadTimeUnknown: p.leadTimeUnknown,
  leadTimeMedian: durOpt(p.leadTimeMedianMs),
  timeToRestoreMedian: durOpt(p.timeToRestoreMedianMs),
});

const WIRE_CHANGE_KIND: Record<DeliveryChangeKind, WireChangeKind> = {
  pull_request: WireChangeKind.PULL_REQUEST,
  commit: WireChangeKind.COMMIT,
  release: WireChangeKind.RELEASE,
  unknown: WireChangeKind.UNSPECIFIED,
};

const WIRE_STAGE_KIND: Record<DeliveryStageKind, WireStageKind> = {
  committed: WireStageKind.COMMITTED,
  release_cut: WireStageKind.RELEASE_CUT,
  promoted: WireStageKind.PROMOTED,
  verified: WireStageKind.VERIFIED,
  regressed: WireStageKind.REGRESSED,
  rolled_back: WireStageKind.ROLLED_BACK,
  alert_fired: WireStageKind.ALERT_FIRED,
  unknown: WireStageKind.UNSPECIFIED,
};

const wireChange = (c: DeliveryChange) => ({
  id: c.id,
  kind: WIRE_CHANGE_KIND[c.kind],
  prNumber: c.prNumber,
  repository: c.repository,
  title: c.title,
  author: c.author,
  commits: c.commits.map((k) => ({ sha: k.sha, subject: k.subject, author: k.author, time: tsOpt(k.timeMs) })),
  project: c.project,
  releaseId: c.releaseId,
  releaseVersion: c.releaseVersion,
  stages: c.stages.map((s) => ({
    kind: WIRE_STAGE_KIND[s.kind],
    at: tsOpt(s.atMs),
    environmentId: s.envId,
    environmentName: s.envName,
    releaseVersion: s.releaseVersion,
    promotionId: s.promotionId,
    targets: s.targets,
    alertRule: s.alertRule,
    countsAsFailure: s.countsAsFailure,
  })),
  failed: c.failed,
});

export function deliveryHandlers(fixtures: ObservabilityApi = createShopApi(), { clock = demoNow }: { clock?: PackClock } = {}): MockHandlers {
  return completed(DeliveryInsightsService, mockService(DeliveryInsightsService, {
    listReleases: async (req) => {
      const scope = req.scope;
      const res = await fixtures.listReleases({
        orgId: scope?.orgId ?? "",
        projectId: scope?.projectId,
        envIds: [...(scope?.envIds ?? [])],
        window: windowOf(scope?.timeRange, clock) ?? { startMs: 0, endMs: 0 },
        limit: req.limit,
      });
      return {
        releases: res.promotions.map((p) => ({
          promotionId: p.promotionId,
          environmentId: p.envId,
          environmentName: p.envName,
          releaseId: p.releaseId,
          version: p.version,
          gitCommit: p.gitCommit,
          gitTag: p.gitTag,
          promotedAt: ts(p.promotedAtMs),
          promotedBy: p.promotedBy,
          promotedByUserId: p.promotedByUserId,
          kind: p.kind,
        })),
        truncated: res.truncated,
      };
    },
    getDoraMetrics: async (req) => {
      const scope = req.scope;
      const d = await fixtures.getDoraMetrics({
        orgId: scope?.orgId ?? "",
        projectId: scope?.projectId,
        envIds: [...(scope?.envIds ?? [])],
        window: windowOf(scope?.timeRange, clock),
        failureWindowHours: req.failureWindowHours,
      });
      return {
        windowStart: ts(d.windowStartMs),
        windowEnd: ts(d.windowEndMs),
        failureWindowHours: d.failureWindowHours,
        environmentCount: d.environmentCount,
        deploymentFrequency: { ...d.deploymentFrequency },
        leadTime: {
          definition: d.leadTime.definition,
          measuredChanges: d.leadTime.measuredChanges,
          unknownChanges: d.leadTime.unknownChanges,
          unknownReleases: d.leadTime.unknownReleases,
          median: durOpt(d.leadTime.medianMs),
          mean: durOpt(d.leadTime.meanMs),
        },
        changeFailureRate: {
          definition: d.changeFailureRate.definition,
          changes: d.changeFailureRate.changes,
          failedChanges: d.changeFailureRate.failedChanges,
          rate: d.changeFailureRate.rate ?? undefined,
        },
        timeToRestore: wireRestore(d.timeToRestore),
        alertTimeToRestore: d.alertTimeToRestore ? wireRestore(d.alertTimeToRestore) : undefined,
      };
    },
    getDeliveryTrend: async (req) => {
      const scope = req.scope;
      const t = shopTrend(instantOf(clock), {
        envIds: [...(scope?.envIds ?? [])],
        window: windowOf(scope?.timeRange, clock),
        bucket: req.bucket === WireBucket.DAY ? "day" : req.bucket === WireBucket.WEEK ? "week" : undefined,
        groupBy: req.groupBy === WireGroupBy.ENVIRONMENT ? "environment" : req.groupBy === WireGroupBy.WORKLOAD ? "workload" : "none",
        workloads: [...req.workloads],
        failureHours: req.failureWindowHours || 24,
      });
      return {
        windowStart: ts(t.windowStartMs),
        windowEnd: ts(t.windowEndMs),
        bucket: t.bucket === "week" ? WireBucket.WEEK : WireBucket.DAY,
        groupBy: req.groupBy,
        failureWindowHours: t.failureWindowHours,
        series: t.series.map((s) => ({ groupKey: s.groupKey, label: s.label, project: s.project, points: s.points.map(wirePoint), total: wirePoint(s.total), failureDefinition: s.failureDefinition })),
        truncated: t.truncated,
        definitions: { ...t.definitions },
      };
    },
    listDeliveryChanges: async (req) => {
      const scope = req.scope;
      const page = shopChanges(instantOf(clock), {
        envIds: [...(scope?.envIds ?? [])],
        window: windowOf(scope?.timeRange, clock),
        pageSize: req.pageSize,
        pageToken: req.pageToken,
        failureHours: req.failureWindowHours || 24,
      });
      return { changes: page.changes.map(wireChange), nextPageToken: page.nextPageToken, definition: page.definition, failureDefinitions: page.failureDefinitions };
    },
  }));
}
