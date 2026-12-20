// Copyright (c) 2025 Reliant Labs

/**
 * The console's model of control-plane DeliveryInsightsService (contract K5):
 * the release ledger as promotions, and the DORA metrics computed over it.
 *
 * Like ./types.ts these are not the wire types: ./deliveryApi.ts is the one
 * file that maps the wire into these shapes. Times are epoch milliseconds,
 * durations milliseconds. A figure the server leaves unset is `null` here,
 * never 0: an unmeasured lead time is unknown, not instant.
 */

import type { Issue } from "./issuesTypes";
import type { TimeWindow } from "./types";

/**
 * Who and what a delivery request covers. Wire-compatible with the telemetry
 * scope for the shared fields: the org, optionally one project, and the
 * environments (empty: every environment of the org, or of the project).
 * Services and attribute filters mean nothing to the ledger and are not sent.
 */
export interface DeliveryScope {
  orgId: string;
  projectId?: string;
  envIds: string[];
  /**
   * Several projects at once (DeliveryScope.project_ids, the telemetry
   * scope's field 11): the union of their environments. Not with
   * `projectId`, which wins when both are set. Read by the ledger and DORA
   * (deliveryApi.ts); the activity stream's scope has no such field.
   */
  projectIds?: string[];
}

/** One promotion of a release into one environment. A release promoted to three environments is three. */
export interface Promotion {
  promotionId: string;
  envId: string;
  envName: string;
  releaseId: string;
  version: string;
  /** The commit the release was built from; may be empty for an imported ledger. */
  gitCommit: string;
  gitTag: string;
  promotedAtMs: number;
  /** The user's name (email when unnamed), the automation actor, or `import:<name>`. */
  promotedBy: string;
  promotedByUserId: string;
  /** "promote" or "rollback", as the ledger records it. */
  kind: string;
}

export interface PromotionList {
  /** Oldest first. */
  promotions: Promotion[];
  /** The range held more than the limit: these are the newest `limit`. */
  truncated: boolean;
}

/** Releases per day, and what was promoted but did not count. */
export interface DeploymentFrequency {
  definition: string;
  deployments: number;
  perDay: number;
  rollbacks: number;
  reapplies: number;
}

/**
 * Commit → promotion. The ledger records no commit time today, so every
 * deployment is unknown and `medianMs` / `meanMs` are null.
 */
export interface LeadTime {
  definition: string;
  measuredChanges: number;
  unknownChanges: number;
  unknownReleases: number;
  medianMs: number | null;
  meanMs: number | null;
}

export interface ChangeFailureRate {
  definition: string;
  changes: number;
  failedChanges: number;
  /** Null when there were no deployments. */
  rate: number | null;
}

export interface TimeToRestore {
  definition: string;
  /** "release_ledger" for rollback-based MTTR; "alert_events" for the alert-based one. */
  source: string;
  /** Restored incidents: the ones the median and mean cover. */
  failures: number;
  /**
   * Incidents that started in the window and are not restored yet, in neither
   * the median nor the mean: alerts not resolved, or (the ledger) failed
   * changes still running because nothing has replaced them yet. Always 0 for
   * the ledger under the rollback-only default, where the rollback is the replacement.
   */
  ongoing: number;
  medianMs: number | null;
  meanMs: number | null;
}

export interface DoraMetrics {
  windowStartMs: number;
  windowEndMs: number;
  failureWindowHours: number;
  environmentCount: number;
  deploymentFrequency: DeploymentFrequency;
  leadTime: LeadTime;
  changeFailureRate: ChangeFailureRate;
  /** Failed change → the rollback that restored service, from the release ledger. */
  timeToRestore: TimeToRestore;
  /**
   * Alert → resolution, from alert history (A8), a separate measurement from
   * the ledger's. Null when the server leaves field 9 unset (alert history not
   * wired, or unreadable): "no alert-based figure", never "zero incidents" —
   * a set figure with zero counts means alert history was read and nothing fired.
   */
  alertTimeToRestore: TimeToRestore | null;
}

// ── The trend (DeliveryInsightsService.GetDeliveryTrend) ─────────────────────

/** A trend point's width: UTC calendar days, or ISO weeks from Monday 00:00 UTC. */
export type DeliveryBucket = "day" | "week";
/** What one series is: the whole scope, one environment, or one workload. */
export type DeliveryGroupBy = "none" | "environment" | "workload";

/**
 * The four figures over [startMs, endMs): one bucket of a series, or its
 * whole-window total. As in DoraMetrics, a figure with nothing to measure is
 * null, never 0.
 */
export interface DoraPoint {
  startMs: number;
  endMs: number;
  deployments: number;
  rollbacks: number;
  reapplies: number;
  failedChanges: number;
  /** failedChanges / deployments; null when there were no deployments. */
  changeFailureRate: number | null;
  leadTimeMeasured: number;
  leadTimeUnknown: number;
  /** Null when no deployment's commit time is known. */
  leadTimeMedianMs: number | null;
  /** Ledger time to restore over the failed changes; null when none failed. */
  timeToRestoreMedianMs: number | null;
}

export interface DeliveryTrendSeries {
  /** "" for no grouping; the environment id; the workload name. */
  groupKey: string;
  /** What a person reads: the environment's or workload's name ("" for no grouping). */
  label: string;
  /** Environment grouping only: the environment's forge project. */
  project: string;
  /** Oldest first, one per bucket, empty buckets included. */
  points: DoraPoint[];
  /** The series over the whole window. */
  total: DoraPoint;
  /** The failed-change definition this series was counted by. */
  failureDefinition: string;
}

export interface DeliveryDefinitions {
  deploymentFrequency: string;
  leadTime: string;
  changeFailureRate: string;
  timeToRestore: string;
  /** Set when grouped by, or narrowed to, workloads: how a workload's deployment is counted. */
  workloads: string;
}

export interface DeliveryTrend {
  windowStartMs: number;
  windowEndMs: number;
  /** The bucket the server used (it picks one when none was asked for). */
  bucket: DeliveryBucket;
  groupBy: DeliveryGroupBy;
  failureWindowHours: number;
  /** By group key ascending. */
  series: DeliveryTrendSeries[];
  /** More workloads deployed than the server returns (50): these are the busiest. */
  truncated: boolean;
  definitions: DeliveryDefinitions;
}

// ── The value stream (DeliveryInsightsService.ListDeliveryChanges) ───────────

/** A merged pull request, a commit naming none, or a release with no recorded commit range. */
export type DeliveryChangeKind = "pull_request" | "commit" | "release" | "unknown";

/** One step of a change on its way to each environment. */
export type DeliveryStageKind = "committed" | "release_cut" | "promoted" | "verified" | "regressed" | "rolled_back" | "alert_fired" | "unknown";

export interface DeliveryChangeStage {
  kind: DeliveryStageKind;
  /** Null when the server sent no time. */
  atMs: number | null;
  /** The environment, for the per-environment stages; "" otherwise. */
  envId: string;
  envName: string;
  /** The release whose promotion carried the change there. */
  releaseVersion: string;
  promotionId: string;
  /** The components a scoped deploy moved; empty when the whole release moved. */
  targets: string[];
  /** alert_fired only: the alert rule that fired. */
  alertRule: string;
  /**
   * regressed, rolled_back, alert_fired: the environment's DORA policy counts
   * this stage as the change failing there. A regression in an environment
   * whose policy does not count obs_check_regressed is shown, not counted.
   */
  countsAsFailure: boolean;
}

export interface DeliveryChangeCommit {
  sha: string;
  subject: string;
  author: string;
  timeMs: number | null;
}

export interface DeliveryChange {
  id: string;
  kind: DeliveryChangeKind;
  /** Pull requests only; 0 otherwise. */
  prNumber: number;
  /** The repository the release was cut from ("github.com/acme/shop"); "" when none was recorded. */
  repository: string;
  title: string;
  author: string;
  /** Newest first. */
  commits: DeliveryChangeCommit[];
  project: string;
  releaseId: string;
  releaseVersion: string;
  /** Oldest first. */
  stages: DeliveryChangeStage[];
  /** A stage counts as failure: the change failed somewhere by that environment's DORA policy. */
  failed: boolean;
}

export interface DeliveryChangesPage {
  changes: DeliveryChange[];
  /** "" on the last page. */
  nextPageToken: string;
  /** What a change is and how each stage is read, in the server's words. */
  definition: string;
  /** Each environment's failed-change definition (its DORA policy), by environment id. */
  failureDefinitions: Record<string, string>;
}

/** ListReleases' own bounds: the newest `limit` (max 2000) over at most 366 days. */
export const RELEASES_LIMIT = { default: 500, max: 2000 } as const;
export const DELIVERY_MAX_RANGE_DAYS = 366;

// ── Release health (ObservabilityService.GetReleaseHealth) ────────────────────

/**
 * "Did this release make things worse", as the server judges it. The windows,
 * the thresholds, the findings and the verdict are control-plane's (forge's
 * pkg/releasehealth): the console renders them and computes none of them, so
 * it agrees with `forge obs check` and with alerting by construction.
 */
export type ReleaseVerdict = "pass" | "fail" | "inconclusive" | "unknown";

/** The finding codes, as forge's pkg/release spells them (and `not_evaluated` lists them). */
export const RELEASE_FINDING_CODES = [
  "error_rate",
  "latency",
  "new_issue",
  "regressed_issue",
  "alert_firing",
  "workload_restarts",
  // A static site's audit against the previous release's (Site insights): a score drop, or new errors.
  "seo_regressed",
  "a11y_regressed",
] as const;
export type ReleaseFindingCode = (typeof RELEASE_FINDING_CODES)[number];

/** The widths a health check offers on each side: the server's default is 15 minutes, its maximum 6 hours. */
export const HEALTH_WINDOWS = ["15m", "30m", "1h", "6h"] as const;
export type HealthWindow = (typeof HEALTH_WINDOWS)[number];
export const DEFAULT_HEALTH_WINDOW: HealthWindow = "15m";
export const HEALTH_WINDOW_MS: Record<HealthWindow, number> = {
  "15m": 15 * 60_000,
  "30m": 30 * 60_000,
  "1h": 60 * 60_000,
  "6h": 6 * 60 * 60_000,
};

export interface ReleasePromotionRef {
  promotionId: string;
  version: string;
  gitCommit: string;
  promotedAtMs: number;
  /** The release it replaced; empty for the first. */
  previousVersion: string;
}

export interface ServiceWindowStats {
  requests: number;
  /** A fraction, 0..1. */
  errorRate: number;
  p50Ms: number;
  p95Ms: number;
  p99Ms: number;
}

/** One service before and after, over weighted server spans (tail sampling corrected for). */
export interface ServiceHealthDelta {
  service: string;
  before: ServiceWindowStats | null;
  after: ServiceWindowStats | null;
  /** The share (0..1) of after-window traffic the judged version served: rollout progress. */
  versionShare: number;
}

export interface ReleaseAlertRef {
  rule: string;
  fingerprint: string;
  firingAtMs: number;
  labels: Record<string, string>;
}

/** A restart or OOM kill during the after window. */
export interface WorkloadFinding {
  workload: string;
  restarts: number;
  lastTerminatedReason: string;
}

export interface ReleaseFinding {
  /** Null for a code this console does not know (a newer server). */
  code: ReleaseFindingCode | null;
  /** Empty for a finding that is not about one service. */
  service: string;
  /** A fraction for error_rate, a ratio for latency, a count for the rest. */
  value: number;
  threshold: number;
  policy: "fail" | "warn" | string;
  /** One line a person or an agent can act on. */
  message: string;
}

export interface EffectiveThreshold {
  name: string;
  value: string;
  /** "release_shape" (declared in KCL), "default" or "request". */
  source: string;
}

export interface ReleaseHealth {
  promotion: ReleasePromotionRef | null;
  before: TimeWindow | null;
  after: TimeWindow | null;
  /** False while the after window is still open. */
  afterComplete: boolean;
  services: ServiceHealthDelta[];
  newIssues: Issue[];
  regressedIssues: Issue[];
  firingAlerts: ReleaseAlertRef[];
  workloadFindings: WorkloadFinding[];
  verdict: ReleaseVerdict;
  findings: ReleaseFinding[];
  thresholds: EffectiveThreshold[];
  /** Finding codes this server could not check, so a PASS does not cover them. Raw tokens, unknown ones kept. */
  notEvaluated: string[];
}

export interface ReleaseHealthRequest extends DeliveryScope {
  /** Which promotion; absent: the environment's current one. */
  promotionId?: string;
  /** Each side's width; absent: the server's default (15 minutes). */
  windowMs?: number;
}
