// Copyright (c) 2025 Reliant Labs

/**
 * The DeliveryInsightsService wire mapping: the scope → request (only the
 * fields the ledger takes, the window as timestamps, the limit inside the
 * server's bound), and the answer → model, where an unset figure stays null
 * rather than becoming zero.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { create, fromJson } from "@bufbuild/protobuf";

import { GetReleaseHealthResponseSchema, ReleaseFindingCode } from "@/gen/controlplane/services/observability/v1/observability_pb";
import {
  DeliveryBucket,
  DeliveryChangeKind,
  DeliveryChangeStageKind,
  DeliveryGroupBy,
  GetDeliveryTrendResponseSchema,
  ListDeliveryChangesResponseSchema,
} from "@/gen/controlplane/services/delivery_insights/v1/delivery_insights_pb";
import { DurationSchema, TimestampSchema } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { msOf } from "../api";
import {
  deliveryChangesRequest,
  deliveryTrendRequest,
  durationMs,
  findingCodeOf,
  getDoraMetrics,
  getReleaseHealth,
  listReleases,
  mapReleaseHealth,
  toDeliveryChangesPage,
  toDeliveryTrend,
} from "../deliveryApi";
import { deliveryErrorKind } from "../errors";

const client = { listReleases: vi.fn(), getDoraMetrics: vi.fn(), getReleaseHealth: vi.fn() };
vi.mock("../../client", () => ({ getControlPlaneClient: () => client }));

const T = Date.UTC(2026, 9, 14, 12);
const ts = (ms: number) => create(TimestampSchema, { seconds: BigInt(Math.floor(ms / 1000)), nanos: (ms % 1000) * 1e6 });
const dur = (ms: number) => create(DurationSchema, { seconds: BigInt(Math.floor(ms / 1000)), nanos: (ms % 1000) * 1e6 });

beforeEach(() => vi.clearAllMocks());

describe("ListReleases", () => {
  it("sends the org, project, environments and window, and nothing the ledger does not take", async () => {
    client.listReleases.mockResolvedValue({ releases: [], truncated: false });
    await listReleases({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"], window: { startMs: T - 3_600_000, endMs: T } });
    const req = client.listReleases.mock.calls[0][0];
    expect(req.scope).toEqual({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"], timeRange: expect.anything() });
    expect(msOf(req.scope.timeRange.start)).toBe(T - 3_600_000);
    expect(msOf(req.scope.timeRange.end)).toBe(T);
    expect(req.limit).toBe(500);
  });

  it("leaves the project unset when there is none, and caps the limit at the server's 2000", async () => {
    client.listReleases.mockResolvedValue({ releases: [], truncated: false });
    await listReleases({ orgId: "org-1", envIds: [], window: { startMs: 0, endMs: T }, limit: 10_000 });
    const req = client.listReleases.mock.calls[0][0];
    expect(req.scope.projectId).toBeUndefined();
    expect(req.limit).toBe(2000);
  });

  it("sends several projects as project_ids (sorted, once each), and never beside a project", async () => {
    client.listReleases.mockResolvedValue({ releases: [], truncated: false });
    await listReleases({ orgId: "org-1", projectIds: ["shop", "blog", "shop"], envIds: [], window: { startMs: 0, endMs: T } });
    expect(client.listReleases.mock.calls[0][0].scope).toMatchObject({ projectIds: ["blog", "shop"], projectId: undefined });
    await listReleases({ orgId: "org-1", projectId: "shop", projectIds: ["blog"], envIds: [], window: { startMs: 0, endMs: T } });
    expect(client.listReleases.mock.calls[1][0].scope.projectIds).toBeUndefined();
    expect(client.listReleases.mock.calls[1][0].scope.projectId).toBe("shop");
  });

  it("maps each promotion and says when the list was cut", async () => {
    client.listReleases.mockResolvedValue({
      truncated: true,
      releases: [
        {
          promotionId: "p1",
          environmentId: "env-prod",
          environmentName: "prod",
          releaseId: "r1",
          version: "v1.8.3",
          gitCommit: "abc",
          gitTag: "v1.8.3",
          promotedAt: ts(T),
          promotedBy: "Ada Lovelace",
          promotedByUserId: "u1",
          kind: "promote",
        },
      ],
    });
    const out = await listReleases({ orgId: "org-1", envIds: [], window: { startMs: 0, endMs: T } });
    expect(out.truncated).toBe(true);
    expect(out.promotions[0]).toEqual({
      promotionId: "p1",
      envId: "env-prod",
      envName: "prod",
      releaseId: "r1",
      version: "v1.8.3",
      gitCommit: "abc",
      gitTag: "v1.8.3",
      promotedAtMs: T,
      promotedBy: "Ada Lovelace",
      promotedByUserId: "u1",
      kind: "promote",
    });
  });
});

describe("GetDoraMetrics", () => {
  it("sends the window and N, or 0 for the server's defaults", async () => {
    client.getDoraMetrics.mockResolvedValue({});
    await getDoraMetrics({ orgId: "org-1", envIds: [], window: { startMs: T - 86_400_000, endMs: T }, failureWindowHours: 4 });
    expect(client.getDoraMetrics.mock.calls[0][0].failureWindowHours).toBe(4);
    await getDoraMetrics({ orgId: "org-1", envIds: [] });
    expect(client.getDoraMetrics.mock.calls[1][0]).toMatchObject({ failureWindowHours: 0, scope: { timeRange: undefined } });
  });

  it("keeps every unmeasured figure null: lead time unknown is not zero", async () => {
    client.getDoraMetrics.mockResolvedValue({
      windowStart: ts(T - 30 * 86_400_000),
      windowEnd: ts(T),
      failureWindowHours: 24,
      environmentCount: 3,
      deploymentFrequency: { definition: "df", deployments: 13, perDay: 13 / 30, rollbacks: 1, reapplies: 1 },
      leadTime: { definition: "lt", measuredChanges: 0, unknownChanges: 13, unknownReleases: 5 },
      changeFailureRate: { definition: "cfr", changes: 0, failedChanges: 0 },
      timeToRestore: { definition: "ttr", source: "release_ledger", failures: 1, median: dur(3 * 3_600_000), mean: dur(3 * 3_600_000) },
    });
    const m = await getDoraMetrics({ orgId: "org-1", envIds: [] });
    expect(m.leadTime).toEqual({ definition: "lt", measuredChanges: 0, unknownChanges: 13, unknownReleases: 5, medianMs: null, meanMs: null });
    expect(m.changeFailureRate.rate).toBeNull();
    expect(m.timeToRestore).toMatchObject({ source: "release_ledger", medianMs: 3 * 3_600_000 });
    expect(m.deploymentFrequency).toMatchObject({ deployments: 13, rollbacks: 1, reapplies: 1 });
    expect(m).toMatchObject({ windowStartMs: T - 30 * 86_400_000, windowEndMs: T, environmentCount: 3 });
    expect(m.timeToRestore.ongoing).toBe(0);
    expect(m.alertTimeToRestore).toBeNull();
    expect(durationMs(undefined)).toBeNull();
  });

  describe("alert-based time to restore (field 9)", () => {
    const alerts = (t: object) => ({ definition: "alerts", source: "alert_events", ...t });

    it("maps an unset field 9 to null: no figure, not zero incidents", async () => {
      client.getDoraMetrics.mockResolvedValue({ timeToRestore: { definition: "ttr", source: "release_ledger", failures: 1, median: dur(3_600_000) } });
      expect((await getDoraMetrics({ orgId: "org-1", envIds: [] })).alertTimeToRestore).toBeNull();
    });

    it("maps a set field 9 with zero counts to a figure of zero incidents, with no durations", async () => {
      client.getDoraMetrics.mockResolvedValue({ alertTimeToRestore: alerts({ failures: 0, ongoing: 0 }) });
      const m = await getDoraMetrics({ orgId: "org-1", envIds: [] });
      expect(m.alertTimeToRestore).toEqual({ definition: "alerts", source: "alert_events", failures: 0, ongoing: 0, medianMs: null, meanMs: null });
    });

    it("maps resolved incidents with some still ongoing, beside an untouched ledger figure", async () => {
      client.getDoraMetrics.mockResolvedValue({
        timeToRestore: { definition: "ttr", source: "release_ledger", failures: 1, median: dur(3_600_000), mean: dur(3_600_000) },
        alertTimeToRestore: alerts({ failures: 3, ongoing: 2, median: dur(38 * 60_000), mean: dur(52 * 60_000) }),
      });
      const m = await getDoraMetrics({ orgId: "org-1", envIds: [] });
      expect(m.alertTimeToRestore).toEqual({ definition: "alerts", source: "alert_events", failures: 3, ongoing: 2, medianMs: 38 * 60_000, meanMs: 52 * 60_000 });
      expect(m.timeToRestore).toMatchObject({ source: "release_ledger", failures: 1, ongoing: 0, medianMs: 3_600_000 });
    });
  });
});

describe("the ledger's two refusals", () => {
  it("tells a non-member from an unavailable environment", () => {
    expect(deliveryErrorKind(new ConnectError("not a member of this organization", Code.PermissionDenied, new Headers({ "x-forge-error-reason": "not_org_member" })))).toBe("not-member");
    expect(deliveryErrorKind(new ConnectError("one or more environments are not available to this organization", Code.PermissionDenied))).toBe("env-unavailable");
    expect(deliveryErrorKind(new ConnectError("delivery insights are not available to machine credentials", Code.PermissionDenied))).toBe("denied");
    expect(deliveryErrorKind(new ConnectError("boom", Code.Unavailable))).toBe("unavailable");
  });
});

describe("GetReleaseHealth", () => {
  it("asks about one promotion in one environment with the width as a duration, and no window of its own", async () => {
    client.getReleaseHealth.mockResolvedValue(fromJson(GetReleaseHealthResponseSchema, {}));
    await getReleaseHealth({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"], promotionId: "promo-9", windowMs: 30 * 60_000 });
    const req = client.getReleaseHealth.mock.calls[0][0];
    expect(req.scope).toMatchObject({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"] });
    // QueryScope.time_range is required by the validator and ignored by the rpc: a token minute,
    // relative to the server's now, so the request (the generated hook's key) never moves.
    expect(req.scope.timeRange.start).toBeUndefined();
    expect(durationMs(req.scope.timeRange.relative.last)).toBe(60_000);
    expect(req.subject).toEqual({ case: "promotionId", value: "promo-9" });
    expect(durationMs(req.window)).toBe(30 * 60_000);
  });

  it("leaves the subject and the width to the server when unset (the current promotion, 15 minutes)", async () => {
    client.getReleaseHealth.mockResolvedValue(fromJson(GetReleaseHealthResponseSchema, {}));
    await getReleaseHealth({ orgId: "org-1", envIds: ["env-prod"] });
    const req = client.getReleaseHealth.mock.calls[0][0];
    expect(req.subject).toEqual({ case: undefined });
    expect(req.window).toBeUndefined();
  });

  it("maps protojson — int64 strings, enum names, not_evaluated — into the model", () => {
    const h = mapReleaseHealth(
      fromJson(GetReleaseHealthResponseSchema, {
        promotion: { id: "promo-9", releaseVersion: "v1.8.3", gitCommit: "abc", promotedAt: new Date(T).toISOString(), previousReleaseVersion: "v1.8.2" },
        before: { start: new Date(T - 900_000).toISOString(), end: new Date(T).toISOString() },
        after: { start: new Date(T).toISOString(), end: new Date(T + 600_000).toISOString() },
        afterComplete: false,
        services: [{ service: "api", before: { requests: "10350", errorRate: 0.004, p50Ms: 41, p95Ms: 118, p99Ms: 240 }, after: { requests: "10890", errorRate: 0.016, p95Ms: 171 }, versionShare: 0.97 }],
        newIssues: [{ id: "iss-1", status: "ISSUE_STATUS_NEW", events: "38" }],
        regressedIssues: [{ id: "iss-2", status: "ISSUE_STATUS_REGRESSED" }],
        firingAlerts: [{ rule: "HighErrorRate", fingerprint: "f", firingAt: new Date(T + 60_000).toISOString(), labels: { service: "api" } }],
        workloadFindings: [{ workload: "api", restarts: "2", lastTerminatedReason: "OOMKilled" }],
        verdict: "RELEASE_VERDICT_INCONCLUSIVE",
        findings: [{ code: "RELEASE_FINDING_CODE_LATENCY", service: "api", value: 1.45, threshold: 1.25, policy: "warn", message: "slower" }],
        thresholds: [{ name: "max_p95_ratio", value: "1.25", source: "default" }],
        notEvaluated: ["alert_firing", "new_issue", "some_future_code"],
      })
    );
    expect(h.promotion).toEqual({ promotionId: "promo-9", version: "v1.8.3", gitCommit: "abc", promotedAtMs: T, previousVersion: "v1.8.2" });
    expect(h.before).toEqual({ startMs: T - 900_000, endMs: T });
    expect(h.after).toEqual({ startMs: T, endMs: T + 600_000 });
    expect(h.afterComplete).toBe(false);
    expect(h.services[0]).toEqual({
      service: "api",
      before: { requests: 10350, errorRate: 0.004, p50Ms: 41, p95Ms: 118, p99Ms: 240 },
      after: { requests: 10890, errorRate: 0.016, p50Ms: 0, p95Ms: 171, p99Ms: 0 },
      versionShare: 0.97,
    });
    expect(h.newIssues[0]).toMatchObject({ id: "iss-1", status: "new", events: 38 });
    expect(h.regressedIssues[0]).toMatchObject({ id: "iss-2", status: "regressed" });
    expect(h.firingAlerts).toEqual([{ rule: "HighErrorRate", fingerprint: "f", firingAtMs: T + 60_000, labels: { service: "api" } }]);
    expect(h.workloadFindings).toEqual([{ workload: "api", restarts: 2, lastTerminatedReason: "OOMKilled" }]);
    expect(h.verdict).toBe("inconclusive");
    expect(h.findings).toEqual([{ code: "latency", service: "api", value: 1.45, threshold: 1.25, policy: "warn", message: "slower" }]);
    expect(h.thresholds).toEqual([{ name: "max_p95_ratio", value: "1.25", source: "default" }]);
    // Kept raw, unknown codes included: a newer server's code is still something the PASS does not cover.
    expect(h.notEvaluated).toEqual(["alert_firing", "new_issue", "some_future_code"]);
  });

  it("names the site-audit codes, and a code it does not know as null", () => {
    const finding = (code: number) => ({ code: code as ReleaseFindingCode, service: "shop-web", value: 1, threshold: 1, policy: "warn", message: "m" });
    const h = mapReleaseHealth(
      create(GetReleaseHealthResponseSchema, { findings: [finding(ReleaseFindingCode.SEO_REGRESSED), finding(ReleaseFindingCode.A11Y_REGRESSED), finding(99), finding(ReleaseFindingCode.ERROR_RATE)] })
    );
    expect(h.findings.map((f) => f.code)).toEqual(["seo_regressed", "a11y_regressed", null, "error_rate"]);
    expect(findingCodeOf(ReleaseFindingCode.UNSPECIFIED)).toBeNull();
    expect(findingCodeOf(ReleaseFindingCode.BROWSER_ERRORS)).toBeNull();
  });

  it("keeps an unset promotion, window and stats as null, and an unspecified verdict as unknown", () => {
    const h = mapReleaseHealth(fromJson(GetReleaseHealthResponseSchema, { services: [{ service: "worker" }] }));
    expect(h).toMatchObject({ promotion: null, before: null, after: null, verdict: "unknown", notEvaluated: [] });
    expect(h.services[0]).toMatchObject({ before: null, after: null });
  });
});

describe("GetDeliveryTrend", () => {
  it("sends the scope, the bucket and grouping as the wire's enums, and the workloads once each, sorted", () => {
    const req = deliveryTrendRequest({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"], groupBy: "workload", bucket: "week", workloads: ["worker", "api", "worker"], failureWindowHours: 48 });
    expect(req).toMatchObject({ bucket: DeliveryBucket.WEEK, groupBy: DeliveryGroupBy.WORKLOAD, workloads: ["api", "worker"], failureWindowHours: 48 });
    expect(req.scope).toMatchObject({ orgId: "org-1", projectId: "shop", envIds: ["env-prod"] });
    // No bucket asked for: the server picks; no grouping: one series.
    expect(deliveryTrendRequest({ orgId: "org-1", envIds: [], groupBy: "none" })).toMatchObject({ bucket: DeliveryBucket.UNSPECIFIED, groupBy: DeliveryGroupBy.UNSPECIFIED, workloads: [], failureWindowHours: 0 });
  });

  it("keeps a figure the server left unset as null, never 0", () => {
    const t = toDeliveryTrend(
      create(GetDeliveryTrendResponseSchema, {
        windowStart: ts(T - 86_400_000),
        windowEnd: ts(T),
        bucket: DeliveryBucket.DAY,
        groupBy: DeliveryGroupBy.ENVIRONMENT,
        failureWindowHours: 24,
        truncated: true,
        definitions: { changeFailureRate: "rolled back within 24h", workloads: "" },
        series: [
          {
            groupKey: "env-prod",
            label: "prod",
            project: "shop",
            points: [{ start: ts(T - 86_400_000), end: ts(T), deployments: 0, leadTimeUnknown: 1 }],
            total: { start: ts(T - 86_400_000), end: ts(T), deployments: 4, failedChanges: 1, changeFailureRate: 0.25, leadTimeMedian: dur(90_000), timeToRestoreMedian: dur(1_800_000) },
          },
          // A series a server labels with its key only.
          { groupKey: "api" },
        ],
      })
    );
    expect(t).toMatchObject({ windowStartMs: T - 86_400_000, windowEndMs: T, bucket: "day", groupBy: "environment", truncated: true });
    expect(t.series[0]!.points[0]).toMatchObject({ deployments: 0, changeFailureRate: null, leadTimeMedianMs: null, timeToRestoreMedianMs: null, leadTimeUnknown: 1 });
    expect(t.series[0]!.total).toMatchObject({ deployments: 4, failedChanges: 1, changeFailureRate: 0.25, leadTimeMedianMs: 90_000, timeToRestoreMedianMs: 1_800_000 });
    // The series' own failure definition falls back to the response's.
    expect(t.series[0]!.failureDefinition).toBe("rolled back within 24h");
    expect(t.series[1]).toMatchObject({ label: "api", total: { deployments: 0, changeFailureRate: null } });
  });
});

describe("ListDeliveryChanges", () => {
  it("asks for a page inside the server's bound", () => {
    expect(deliveryChangesRequest({ orgId: "org-1", envIds: [] })).toMatchObject({ pageSize: 50, failureWindowHours: 0 });
    expect(deliveryChangesRequest({ orgId: "org-1", envIds: [], pageSize: 1000 }).pageSize).toBe(200);
  });

  it("maps each change and its stages, a kind it does not know as unknown", () => {
    const page = toDeliveryChangesPage(
      create(ListDeliveryChangesResponseSchema, {
        nextPageToken: "n",
        definition: "A change is…",
        failureDefinitions: { "env-prod": "rollback or alert:HighErrorRate within 4h" },
        changes: [
          {
            id: "rel-1/pr-7",
            kind: DeliveryChangeKind.PULL_REQUEST,
            prNumber: 7,
            repository: "github.com/acme/shop",
            title: "feat",
            author: "ada",
            commits: [{ sha: "abc", subject: "feat", author: "ada", time: ts(T - 1000) }, { sha: "def" }],
            releaseVersion: "v1",
            stages: [
              { kind: DeliveryChangeStageKind.PROMOTED, at: ts(T), environmentId: "env-prod", environmentName: "prod", releaseVersion: "v2", promotionId: "p1", targets: ["api"] },
              { kind: 42 as DeliveryChangeStageKind },
              { kind: DeliveryChangeStageKind.ALERT_FIRED, at: ts(T + 1000), environmentId: "env-prod", alertRule: "HighErrorRate", countsAsFailure: true },
            ],
            failed: true,
          },
          { id: "x", kind: 9 as DeliveryChangeKind },
        ],
      })
    );
    expect(page.nextPageToken).toBe("n");
    expect(page.definition).toBe("A change is…");
    const [c, odd] = page.changes;
    expect(c).toMatchObject({ kind: "pull_request", prNumber: 7, repository: "github.com/acme/shop", failed: true });
    expect(c!.commits).toEqual([
      { sha: "abc", subject: "feat", author: "ada", timeMs: T - 1000 },
      { sha: "def", subject: "", author: "", timeMs: null },
    ]);
    expect(c!.stages[0]).toEqual({ kind: "promoted", atMs: T, envId: "env-prod", envName: "prod", releaseVersion: "v2", promotionId: "p1", targets: ["api"], alertRule: "", countsAsFailure: false });
    expect(c!.stages[1]).toMatchObject({ kind: "unknown", atMs: null });
    expect(c!.stages[2]).toMatchObject({ kind: "alert_fired", alertRule: "HighErrorRate", countsAsFailure: true });
    expect(page.failureDefinitions).toEqual({ "env-prod": "rollback or alert:HighErrorRate within 4h" });
    expect(odd!.kind).toBe("unknown");
  });
});
