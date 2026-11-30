// Copyright (c) 2026 Reliant Labs

/**
 * The `overview-portfolio` overlay: Acme's org as the pages across several
 * projects see it, when more than shop is live (the Overview and the
 * aggregate pages, Console/aggregate/; their screenshots). On top of shop's
 * story it deploys three more of the catalog's apps and records a fourth's
 * tests and releases:
 *
 *   mobile-api       3 backend workloads in prod, quiet: errors flat, a few moderate findings
 *   billing          billing-service's app: 3 workloads, one degraded, errors up 3.6× on yesterday
 *   docs             a static site in prod: nothing traced, tests none
 *   design-system    not deployed: tests and coverage on main, a release cut yesterday
 *
 * and gives the catalog a second checkout of infra (another path), so the
 * idle fold names two projects of one name. Every read the Overview makes
 * answers for them: the org's environments and their statuses, the
 * per-project and the across-projects panels, the test and vulnerability
 * portfolios, project costs, releases and issues; and for the aggregate
 * pages their test runs and flaky tests, changes, usage by project, and
 * their product analytics and speed (shop's own, scaled to each app's
 * traffic: SCALE). shop's own answers come from the pack unchanged; an
 * answer across projects is shop's plus theirs.
 */

import { create, type Message } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import {
  DeployEnvironmentLifetime,
  DeployObservedState,
  DeployRunState,
  DeploySecretPosture,
  DeployServingPath,
  DeployTier,
  DeployVerdict,
} from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { BillingService, OrganizationUsageGroupBy } from "@/gen/controlplane/services/billing/v1/billing_pb";
import { ChangesService } from "@/gen/controlplane/services/changes/v1/changes_pb";
import { DashboardService, DashboardSource } from "@/gen/controlplane/services/dashboard/v1/dashboard_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { IssuesService } from "@/gen/controlplane/services/issues/v1/issues_pb";
import { ObservabilityService } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { GetTestPortfolioResponseSchema, TestsService } from "@/gen/controlplane/services/tests/v1/tests_pb";
import { VulnerabilityService } from "@/gen/controlplane/services/vulnerability/v1/vulnerability_pb";
import { ListProjectsWithAppsResponseSchema, ProjectService } from "@/gen/reliant/v1/project_pb";
import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";
import type { Issue } from "@/services/controlPlane/observability/issuesTypes";
import { WireIngestState, WireRunOutcome, WireRunSource, type WirePortfolioProject } from "@/services/controlPlane/tests/wire";

import { portfolioWire } from "@/components/Forge/Tests/portfolioFixtures";
import { defineFixturePack, type FixturePack } from "../../transport";
import catalogJson from "../data/catalog.json?raw";
import { billingScenarioHandlers } from "../handlers/billing";
import { changesHandlers } from "../handlers/changes";
import { consoleScenarioHandlers } from "../handlers/console";
import { dashboardsHandlers } from "../handlers/dashboards";
import { completed, withMessageRequests } from "../handlers/defaults";
import { issuesHandlers, wireIssue } from "../handlers/issues";
import { modelScope, observabilityHandlers } from "../handlers/observability";
import { DEMO_ENVS } from "../handlers/scope";
import { securityHandlers } from "../handlers/security";
import { withSpeedInsights } from "../handlers/speedInsights";
import { testsHandlers } from "../handlers/tests";
import { ts } from "../handlers/wire";
import { createShopApi } from "../model/shopApi";
import { DATA_ANCHOR, packJson } from "../packJson";
import { DAY, demoNow, HOUR, MINUTE } from "../shopStory";

type Handler = (req: never) => unknown;
type AnyMessage = Message & Record<string, unknown>;

const key = (service: { typeName: string }, method: string) => `${service.typeName}/${method}`;

/** A message's fields as an init object: what may be spread and extended, then completed again. */
function fields(msg: unknown): Record<string, unknown> {
  if (!msg || typeof msg !== "object") return {};
  const { $typeName: _type, ...rest } = msg as Record<string, unknown>;
  return rest;
}

// ── The apps ────────────────────────────────────────────────────────────────

interface ExtraWorkload {
  name: string;
  tier: DeployTier;
  verdict: DeployVerdict;
  url?: string;
}

interface ExtraApp {
  app: string;
  envId: string;
  /** Its other long-lived environments: one promoted to (deployed), or recorded with nothing promoted yet. */
  otherEnvs?: { id: string; name: string; deployed: boolean }[];
  /** Live in prod: its workloads, release, the window's figures (24 hours), and its errors per hour, oldest first. */
  workloads: ExtraWorkload[];
  release: { version: string; ageMs: number };
  requests: number;
  errors: number;
  priorErrors: number;
  p95: number;
  p50: number;
  hourly: number[];
  costUsd: number;
}

const EXTRAS: readonly ExtraApp[] = [
  {
    app: "billing",
    envId: "env-billing-prod",
    otherEnvs: [{ id: "env-billing-staging", name: "staging", deployed: true }],
    workloads: [
      { name: "billing-api", tier: DeployTier.BACKEND, verdict: DeployVerdict.CONVERGED },
      { name: "ledger-worker", tier: DeployTier.BACKEND, verdict: DeployVerdict.DEGRADED },
      { name: "invoicer", tier: DeployTier.BACKEND, verdict: DeployVerdict.CONVERGED },
    ],
    release: { version: "v0.19.0-rc.2", ageMs: 2 * HOUR },
    requests: 96_400,
    errors: 186,
    priorErrors: 51,
    p95: 1840,
    p50: 212,
    hourly: [2, 1, 3, 2, 2, 1, 2, 3, 2, 2, 1, 2, 2, 3, 2, 2, 3, 4, 6, 9, 22, 41, 38, 29],
    costUsd: 21.07,
  },
  {
    app: "mobile-api",
    envId: "env-mobile-prod",
    otherEnvs: [{ id: "env-mobile-dev", name: "dev", deployed: false }],
    workloads: [
      { name: "api", tier: DeployTier.BACKEND, verdict: DeployVerdict.CONVERGED },
      { name: "push", tier: DeployTier.BACKEND, verdict: DeployVerdict.CONVERGED },
      { name: "worker", tier: DeployTier.BACKEND, verdict: DeployVerdict.CONVERGED },
    ],
    release: { version: "v2.4.1", ageMs: 3 * DAY },
    requests: 182_300,
    errors: 12,
    priorErrors: 11,
    p95: 312,
    p50: 41,
    hourly: [1, 0, 0, 1, 0, 0, 1, 0, 1, 0, 0, 1, 0, 0, 1, 1, 0, 0, 1, 0, 1, 1, 0, 1],
    costUsd: 12.4,
  },
  {
    app: "docs",
    envId: "env-docs-prod",
    workloads: [{ name: "docs-web", tier: DeployTier.STATIC, verdict: DeployVerdict.CONVERGED, url: "https://docs.acme.dev" }],
    release: { version: "v0.9.0", ageMs: 3 * DAY },
    requests: 0,
    errors: 0,
    priorErrors: 0,
    p95: 0,
    p50: 0,
    hourly: new Array(24).fill(0),
    costUsd: 0,
  },
];

const EXTRA_BY_ENV = new Map(EXTRAS.map((extra) => [extra.envId, extra]));
const OTHER_ENV = new Map(EXTRAS.flatMap((extra) => (extra.otherEnvs ?? []).map((env) => [env.id, { extra, env }] as const)));
const SHOP_PROD_ENV = DEMO_ENVS.find((env) => env.name === "prod")!.id;

/** Each app's product traffic as a share of shop's: its analytics, events and speed are shop's, scaled. */
const SCALE: Record<string, number> = { billing: 0.38, "mobile-api": 0.64, docs: 1.45 };

/** Each app's hosting, per category, as a share of shop's (usage by project); absent, none. */
const USAGE_SCALE: Record<string, Partial<Record<string, number>>> = {
  billing: { hosted_apps: 0.74, databases: 1.6 },
  "mobile-api": { hosted_apps: 0.52, databases: 0.4 },
  docs: { static_hosting: 0.35 },
};

/** Tests recorded per app: how many of shop's runs each mirrors, its runs' offset back in time, and its flaky tests' share. */
const RUNS: Record<string, { runs: number; offsetMs: number; flaky: number }> = {
  billing: { runs: 9, offsetMs: 23 * MINUTE, flaky: 2 },
  "mobile-api": { runs: 6, offsetMs: 2 * HOUR + 11 * MINUTE, flaky: 0 },
  "design-system": { runs: 5, offsetMs: 7 * HOUR, flaky: 1 },
};

/** shop's product events (track()) in the last 7 days: name, events, users. Every other app sends a share of them (SCALE). */
const PRODUCT_EVENTS: [string, number, number][] = [
  ["product.view_product", 18_420, 3_110],
  ["product.add_to_cart", 4_870, 1_402],
  ["product.begin_checkout", 1_964, 811],
  ["product.purchase", 1_210, 655],
  ["product.search", 6_305, 1_988],
  ["product.sign_up", 496, 496],
];

/** The events catalog's answer for a share of shop's events. */
function eventsCatalog(factor: number) {
  return {
    kind: "sql",
    unit: "",
    columns: ["events", "users", "last_seen"],
    rows: PRODUCT_EVENTS.map(([event, events, users]) => ({
      group: { event },
      values: [Math.round(events * factor), Math.round(users * Math.min(1, factor)), Math.floor((demoNow() - 3 * MINUTE) / 1000)],
      missingValueIndexes: [],
    })).sort((a, b) => b.values[0]! - a.values[0]!),
  };
}

/** Changes (Forge Changes) in each app's prod: key and description. */
const CHANGES: Record<string, [string, string][]> = {
  billing: [
    ["ledger-batch-reserve", "Reserve credits for a whole invoice in one transaction"],
    ["invoice-pdf-v2", "The new invoice PDF layout"],
  ],
  "mobile-api": [["push-quiet-hours", "Hold non-urgent pushes overnight in the user's time zone"]],
};
const EXTRA_BY_APP = new Map(EXTRAS.map((extra) => [extra.app, extra]));
const SHOP_ENV_IDS = new Set<string>(DEMO_ENVS.map((env) => env.id));

/** Tests on each project's default branch: [passed, judged runs], and coverage per language [covered, statements]. */
const TESTS: Record<string, { passed: number; runs: number; coverage: Record<string, [number, number]> }> = {
  billing: { passed: 48, runs: 52, coverage: { go: [239_755, 301_200], ts: [100_174, 123_325] } },
  "mobile-api": { passed: 24, runs: 25, coverage: { go: [14_210, 20_836] } },
  "design-system": { passed: 99, runs: 100, coverage: { ts: [31_420, 42_460] } },
};

/** Findings in each project's environments: critical, high, medium. */
const VULNS: Record<string, [number, number, number]> = {
  billing: [0, 1, 4],
  "mobile-api": [0, 0, 2],
  docs: [0, 0, 1],
  "design-system": [0, 0, 1],
};

/** Releases cut, newest first per project: version, age, subject, author. */
const RELEASES: Record<string, [string, number, string, string][]> = {
  billing: [
    ["v0.19.0-rc.2", 2 * HOUR, "feat(ledger): reserve credits in one transaction", "sam"],
    ["v0.19.0-rc.1", 9 * HOUR, "fix(invoicer): round tax per line, not per invoice", "sam"],
    ["v0.18.4", 4 * DAY, "chore: bump stripe-go to v82", "priya"],
  ],
  "design-system": [["v1.41.0", DAY, "feat(tokens): density-free table rows", "jon"]],
  docs: [["v0.9.0", 3 * DAY, "docs: the deploy guide for static sites", "maya"]],
  "mobile-api": [["v2.4.1", 3 * DAY, "fix(push): retry APNs on 429 with backoff", "jon"]],
};

/** Open issues of the extras' prod environments, most events first. */
const ISSUES: { app: string; id: string; service: string; title: string; culprit: string; events: number; firstSeenAgo: number; firstRelease: string; hourly: number[] }[] = [
  {
    app: "billing",
    id: "iss-billing-deadlock",
    service: "ledger-worker",
    title: "pq: deadlock detected",
    culprit: "billing.ReserveCredits in internal/ledger/reserve.go",
    events: 141,
    firstSeenAgo: 2 * HOUR,
    firstRelease: "v0.19.0-rc.2",
    hourly: [...new Array(21).fill(0), 31, 62, 48],
  },
  {
    app: "billing",
    id: "iss-billing-timeout",
    service: "billing-api",
    title: "upstream timeout",
    culprit: "StripeClient.CreateInvoice in internal/invoicer/stripe.go",
    events: 29,
    firstSeenAgo: 6 * DAY,
    firstRelease: "v0.18.4",
    hourly: [1, 1, 2, 0, 1, 1, 2, 1, 1, 2, 1, 1, 0, 1, 2, 1, 1, 2, 2, 2, 1, 2, 1, 1],
  },
  {
    app: "mobile-api",
    id: "iss-mobile-introspect",
    service: "api",
    title: "401 from token introspection",
    culprit: "auth.Introspect in internal/auth/zitadel.go",
    events: 9,
    firstSeenAgo: 12 * DAY,
    firstRelease: "v2.3.0",
    hourly: [1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 0, 1, 0, 1, 0, 0, 1, 0, 1, 0],
  },
];

// ── The catalog: a second checkout of infra ─────────────────────────────────

const at = (ago: number) => new Date(DATA_ANCHOR - ago).toISOString();

function catalog() {
  const parsed = JSON.parse(catalogJson) as { projects: { project: Record<string, unknown>; [key: string]: unknown }[] };
  const infra = parsed.projects.find((row) => row.project.id === "shop-proj-infra");
  if (infra) {
    parsed.projects.push({
      ...infra,
      project: { ...infra.project, id: "shop-proj-infra-work", path: "/home/alex/work/infra", createdAt: at(20 * DAY), updatedAt: at(9 * DAY), lastActive: at(9 * DAY) },
      checkouts: [],
    });
  }
  return packJson(ListProjectsWithAppsResponseSchema, parsed);
}

// ── Answers ─────────────────────────────────────────────────────────────────

function environment(extra: ExtraApp, other?: { id: string; name: string; deployed: boolean }) {
  const now = demoNow();
  const id = other?.id ?? extra.envId;
  const name = other?.name ?? "prod";
  return {
    id,
    name,
    project: extra.app,
    lifetime: DeployEnvironmentLifetime.PERSISTENT,
    secretPosture: DeploySecretPosture.WRITE_ONLY,
    hostedSlot: true,
    namespace: `${extra.app}-${name}`,
    currentPromotionId: other && !other.deployed ? "" : `promo-${id}-${extra.release.version}`,
    createdAt: ts(now - 40 * DAY),
    updatedAt: ts(now - extra.release.ageMs),
    convergesPromotions: true,
    protected: !other,
  };
}

/** Every long-lived environment of an extra: prod, then the rest. */
const environmentsOf = (extra: ExtraApp) => [environment(extra), ...(extra.otherEnvs ?? []).map((other) => environment(extra, other))];

function status(extra: ExtraApp) {
  const now = demoNow();
  const worst = extra.workloads.some((w) => w.verdict === DeployVerdict.DEGRADED) ? DeployVerdict.DEGRADED : DeployVerdict.CONVERGED;
  return {
    deployments: extra.workloads.map((w) => ({
      deployment: {
        id: `dep-${extra.app}-${w.name}`,
        environmentId: extra.envId,
        name: w.name,
        tier: w.tier,
        runState: DeployRunState.RUNNING,
        artifact: w.name,
        createdAt: ts(now - 40 * DAY),
        updatedAt: ts(now - extra.release.ageMs),
        observed: {
          state: w.verdict === DeployVerdict.DEGRADED ? DeployObservedState.DEGRADED : DeployObservedState.READY,
          replicas: 1,
          reconciledAt: ts(now - 2 * MINUTE),
          url: w.url ?? "",
          urlServingPath: w.tier === DeployTier.STATIC ? DeployServingPath.EDGE : DeployServingPath.INGRESS,
        },
      },
      verdict: w.verdict,
      observedAt: ts(now - 2 * MINUTE),
    })),
    currentPromotion: {
      id: `promo-${extra.envId}-${extra.release.version}`,
      environmentId: extra.envId,
      releaseVersion: extra.release.version,
      promotedByActor: "rc-train",
      createdAt: ts(now - extra.release.ageMs),
    },
    environmentVerdict: worst,
    observedAt: ts(now - 2 * MINUTE),
  };
}

/** A panel's figures for `extras` over `window`: summed counts, and the one app's percentiles (a percentile is never added). */
function extraSeries(extras: readonly ExtraApp[], labels: readonly string[], kind: string, window: { startMs: number; endMs: number }, prior: boolean) {
  const sum = (pick: (extra: ExtraApp) => number) => extras.reduce((total, extra) => total + pick(extra), 0);
  const one = extras.length === 1 ? extras[0]! : null;
  const valueOf = (label: string): number => {
    switch (label) {
      case "requests":
        return sum((e) => e.requests);
      case "errors":
        return sum((e) => (prior ? e.priorErrors : e.errors));
      case "p95":
        return one && one.requests > 0 ? one.p95 : Number.NaN;
      case "p50":
        return one && one.requests > 0 ? one.p50 : Number.NaN;
      default:
        return Number.NaN;
    }
  };
  if (kind !== "line") return labels.map((label) => ({ label, group: {}, points: [], value: valueOf(label) }));
  // The server's ~120 buckets over the window, each hour's count spread over its five.
  const buckets = 120;
  const step = (window.endMs - window.startMs) / buckets;
  return labels.map((label) => ({
    label,
    group: {},
    points: Array.from({ length: buckets }, (_, i) => {
      const hour = Math.floor((i * 24) / buckets);
      const value = label === "errors" ? sum((e) => (e.hourly[hour] ?? 0) / 5) : label === "requests" ? sum((e) => e.requests / buckets) : 0;
      return { time: ts(window.startMs + i * step), value, null: false, partial: false };
    }),
    value: Number.NaN,
  }));
}

function extraIssue(seed: (typeof ISSUES)[number]): Issue {
  const now = demoNow();
  const extra = EXTRA_BY_APP.get(seed.app)!;
  return {
    id: seed.id,
    platform: "server",
    envId: extra.envId,
    envName: "prod",
    service: seed.service,
    fingerprint: seed.id,
    title: seed.title,
    culprit: seed.culprit,
    exceptionType: "",
    status: seed.firstSeenAgo < DAY ? "new" : "unresolved",
    firstSeenMs: now - seed.firstSeenAgo,
    firstVersion: seed.firstRelease,
    firstRelease: seed.firstRelease,
    lastSeenMs: now - 4 * MINUTE,
    lastVersion: extra.release.version,
    events: seed.events,
    affected: Math.ceil(seed.events / 3),
    trend: seed.hourly.map((events, i) => ({ hourMs: now - (seed.hourly.length - i) * HOUR, events })),
    resolvedAtMs: 0,
    resolvedVersion: "",
    regressedAtMs: 0,
    ignoredUntilMs: 0,
    mergedInto: "",
    symbolicated: true,
    version: 1,
    assignee: null,
    incidentKey: "",
    relatedCount: 0,
  };
}

function testsRow(project: string): WirePortfolioProject | null {
  const t = TESTS[project];
  if (!t) return null;
  const run = RUNS[project];
  const at = timestampFromMs(demoNow() - (run?.offsetMs ?? 5 * HOUR) - 40 * MINUTE);
  const commit = sha(`${project}-0`);
  const totals = { passed: BigInt(t.passed * 12), failed: 0n, skipped: 3n, retryPassed: 0n };
  return {
    project,
    hasRuns: true,
    branch: "main",
    latest: { gitCommit: commit, treeHash: commit, lanes: ["unit"], runCount: 1, totals, reportDigest: "", updatedAt: at },
    lastRun: {
      runId: `${project}-latest`,
      project,
      gitCommit: commit,
      treeHash: commit,
      dirty: false,
      branch: "main",
      baseSha: "",
      lane: "unit",
      source: WireRunSource.CI,
      environmentId: "",
      startedAt: at,
      finishedAt: at,
      exitCode: 0,
      outcome: WireRunOutcome.PASSED,
      ingestState: WireIngestState.INGESTED,
      ingestError: "",
      totals,
      forgeVersion: "",
      uploadedBy: "ci",
      createdAt: at,
    },
    coverage: Object.entries(t.coverage).map(([lang, [covered, statements]]) => ({
      lang,
      granularity: "statement",
      combined: { covered: BigInt(covered), statements: BigInt(statements), percent: Math.round((covered / statements) * 1000) / 10 },
      projects: 1,
    })),
    passRate: t.passed / t.runs,
    passRateRuns: t.runs,
    suspectedCount: 0,
    flakyCount: 0,
    quarantinedCount: 0,
  };
}

/** A timestamp `ms` earlier. */
function earlier(stamp: unknown, ms: number) {
  const t = stamp as { seconds: bigint; nanos: number } | undefined;
  return t ? { seconds: t.seconds - BigInt(Math.round(ms / 1000)), nanos: t.nanos } : undefined;
}

const secondsOf = (stamp: unknown) => Number((stamp as { seconds?: bigint } | undefined)?.seconds ?? 0n);

/** A stable short hex for a seed: an extra's commit. */
function sha(seed: string): string {
  let h = 2166136261;
  for (const c of seed) h = Math.imul(h ^ c.charCodeAt(0), 16777619);
  return ((h >>> 0).toString(16).padStart(8, "0") + (Math.imul(h, 2654435761) >>> 0).toString(16).padStart(8, "0")).repeat(3).slice(0, 40);
}

/** Of the projects a list read names (none: every one), the extras with `table`'s data. */
function namedExtras<T>(req: { project?: string; projects?: string[] }, table: Record<string, T>): [string, T][] {
  const named = req.project ? [req.project] : (req.projects ?? []);
  return Object.entries(table).filter(([project]) => named.length === 0 || named.includes(project));
}

/** A column that is a rate, a time or a score, not a count: it is never scaled by traffic. */
const NOT_A_COUNT = /rate|pct|percent|conversion|ratio|avg|median|p\d\d|lcp|inp|cls|fcp|ttfb|score|duration|_ms/i;

/**
 * shop's answer as another app's (`one`), or as several apps' together:
 * counts scaled by `factor`; a rate, a time or a score kept (across apps), or
 * moved a little the same way (one app), so the rows differ.
 */
function scaled(res: AnyMessage, factor: number, one: boolean): Record<string, unknown> {
  const countUnit = res.unit === "" || res.unit === "count";
  const scaler = (count: boolean) => (v: number) => (!Number.isFinite(v) ? v : count ? Math.round(v * factor) : one ? v * (1 + (factor - 1) * 0.12) : v);
  const columns = (res.columns as string[]) ?? [];
  const rows = ((res.rows as { values: number[] }[]) ?? []).map((row) => ({
    ...fields(row),
    values: row.values.map((v, i) => scaler(countUnit && !NOT_A_COUNT.test(columns[i] ?? ""))(v)),
  }));
  const series = ((res.series as { label: string; value: number; points: { value: number }[] }[]) ?? []).map((s) => {
    const scale = scaler(countUnit && !NOT_A_COUNT.test(s.label));
    return { ...fields(s), value: scale(s.value), points: s.points.map((point) => ({ ...fields(point), value: scale(point.value) })) };
  });
  return { ...fields(res), rows, series };
}

function overviewHandlers(): MockHandlers {
  const consoleBase = consoleScenarioHandlers() as Record<string, Handler>;
  const story = createShopApi();
  const obsBase = withSpeedInsights(observabilityHandlers(story)) as Record<string, Handler>;
  const issuesBase = issuesHandlers(story) as Record<string, Handler>;
  const testsBase = testsHandlers() as Record<string, Handler>;
  const vulnBase = securityHandlers() as Record<string, Handler>;
  const billingBase = billingScenarioHandlers() as Record<string, Handler>;
  const changesBase = changesHandlers() as Record<string, Handler>;
  const dashboardsBase = dashboardsHandlers(story) as Record<string, Handler>;
  const call = async (map: Record<string, Handler>, k: string, req: unknown) => (await map[k]!(req as never)) as AnyMessage;

  const LIST_ENVS = key(DeployService, "ListEnvironments");
  const GET_STATUS = key(DeployService, "GetStatus");
  const LIST_RELEASES = key(DeployService, "ListReleases");
  const QUERY_PANEL = key(ObservabilityService, "QueryPanel");
  const LIST_ISSUES = key(IssuesService, "ListIssues");
  const TEST_PORTFOLIO = key(TestsService, "GetTestPortfolio");
  const VULN_PORTFOLIO = key(VulnerabilityService, "GetVulnerabilityPortfolio");
  const PROJECT_COST = key(BillingService, "GetProjectCost");
  const LIST_RUNS = key(TestsService, "ListTestRuns");
  const LIST_FLAKY = key(TestsService, "ListFlakyTests");
  const LIST_CHANGES = key(ChangesService, "ListChanges");
  const ORG_USAGE = key(BillingService, "ListOrganizationUsage");
  const GET_DASHBOARD = key(DashboardService, "GetDashboard");

  return {
    [key(ProjectService, "ListProjectsWithApps")]: () => catalog(),

    [LIST_ENVS]: async (req: { project?: string; projects?: string[] }) => {
      const res = await call(consoleBase, LIST_ENVS, req);
      const named = req.project ? [req.project] : (req.projects ?? []);
      const extras = EXTRAS.filter((extra) => named.length === 0 || named.includes(extra.app));
      return { ...fields(res), environments: [...((res.environments as unknown[]) ?? []), ...extras.flatMap(environmentsOf)] };
    },

    [GET_STATUS]: (req: { environmentId: string }) => {
      const extra = EXTRA_BY_ENV.get(req.environmentId);
      if (extra) return status(extra);
      const other = OTHER_ENV.get(req.environmentId);
      if (other) return other.env.deployed ? { ...status(other.extra), deployments: [] } : { deployments: [], observedAt: ts(demoNow() - 2 * MINUTE) };
      return call(consoleBase, GET_STATUS, req);
    },

    [LIST_RELEASES]: async (req: { project?: string; projects?: string[]; limit?: number }) => {
      const res = await call(consoleBase, LIST_RELEASES, req);
      const named = req.project ? [req.project] : (req.projects ?? []);
      const now = demoNow();
      const extras = Object.entries(RELEASES)
        .filter(([project]) => named.length === 0 || named.includes(project))
        .flatMap(([project, cuts]) =>
          cuts.map(([version, age, subject, author]) => ({
            id: `rel-${project}-${version}`,
            version,
            gitTag: version,
            project,
            createdAt: ts(now - age),
            provenance: { branch: "main", tag: version, commitSubject: subject, commitAuthor: author, commit: sha(`${project}-${version}`) },
          })),
        );
      const shop = ((res.releases as { createdAt?: { seconds: bigint } }[]) ?? []).filter(() => named.length === 0 || named.includes("shop"));
      const all = [...shop, ...extras].sort((a, b) => Number((b.createdAt?.seconds ?? 0n) - (a.createdAt?.seconds ?? 0n)));
      return { ...fields(res), releases: all.slice(0, req.limit && req.limit > 0 ? req.limit : undefined), nextBeforeReleaseId: "" };
    },

    [QUERY_PANEL]: async (req: { scope?: { projectId?: string; projectIds?: string[]; envIds: string[] }; panel?: { kind: string; series: { label: string }[] } }) => {
      const scope = req.scope;
      const envIds = scope?.envIds ?? [];
      const extras = EXTRAS.filter((extra) => envIds.includes(extra.envId) && (!scope?.projectId || scope.projectId === extra.app));
      if ((req.panel as { id?: string } | undefined)?.id === "product-events-catalog") {
        const withShop = envIds.includes(SHOP_PROD_ENV) && (!scope?.projectId || scope.projectId === "shop") ? 1 : 0;
        return eventsCatalog(withShop + extras.reduce((sum, extra) => sum + (SCALE[extra.app] ?? 0.5), 0));
      }
      if (extras.length === 0) return call(obsBase, QUERY_PANEL, req);
      const red = (req.panel?.series ?? []).some((series) => ["requests", "errors", "p95", "p50"].includes(series.label));
      if (!red) {
        // Product analytics, events and speed: shop's, over shop's prod, scaled to the app (one app alone), or shop's alone across them.
        const one = scope?.projectId ? extras[0]! : null;
        const base = await call(obsBase, QUERY_PANEL, { ...req, scope: { ...scope, projectId: "shop", projectIds: [], envIds: [SHOP_PROD_ENV] } });
        if (one) return scaled(base, SCALE[one.app] ?? 0.5, true);
        // Across projects: shop's and theirs, counted together (the server's one read over the union).
        const withShop = envIds.includes(SHOP_PROD_ENV) ? 1 : 0;
        return scaled(base, withShop + extras.reduce((sum, extra) => sum + (SCALE[extra.app] ?? 0.5), 0), false);
      }
      const window = modelScope(scope as never).window;
      const prior = window.endMs < demoNow() - HOUR;
      const labels = (req.panel?.series ?? []).map((series) => series.label);
      const theirs = extraSeries(extras, labels, req.panel?.kind ?? "number", window, prior);
      const shopEnvs = envIds.filter((id) => SHOP_ENV_IDS.has(id));
      if (shopEnvs.length === 0 || scope?.projectId) return { kind: req.panel?.kind ?? "number", unit: "", series: theirs };
      // Across projects: shop's own answer, plus theirs, counts added (the server's one read over the union).
      const base = await call(obsBase, QUERY_PANEL, { ...req, scope: { ...scope, envIds: shopEnvs, projectIds: (scope?.projectIds ?? []).filter((p) => p === "shop") } });
      const series = (base.series as { label: string; value: number }[]).map((s) => {
        const other = theirs.find((t) => t.label === s.label);
        return s.label === "requests" || s.label === "errors" ? { ...fields(s), value: (Number.isFinite(s.value) ? s.value : 0) + (other?.value ?? 0) } : s;
      });
      return { ...fields(base), series };
    },

    [LIST_ISSUES]: async (req: { scope?: { envIds: string[]; projectIds?: string[] } }) => {
      const envIds = req.scope?.envIds ?? [];
      const shopEnvs = envIds.filter((id) => SHOP_ENV_IDS.has(id));
      const base = shopEnvs.length > 0 ? await call(issuesBase, LIST_ISSUES, { ...req, scope: { ...req.scope, envIds: shopEnvs, projectIds: (req.scope?.projectIds ?? []).filter((p) => p === "shop") } }) : null;
      const theirs = ISSUES.filter((seed) => envIds.includes(EXTRA_BY_APP.get(seed.app)!.envId)).map((seed) => wireIssue(extraIssue(seed)));
      const issues = [...((base?.issues as { events: bigint }[]) ?? []), ...theirs].sort((a, b) => Number(b.events - a.events));
      return { ...fields(base), issues, nextPageToken: "" };
    },

    [TEST_PORTFOLIO]: async (req: { projects: string[] }) => {
      const res = await call(testsBase, TEST_PORTFOLIO, req);
      const rows = (res.projects as unknown as WirePortfolioProject[]).map((row) => testsRow(row.project) ?? row);
      return create(GetTestPortfolioResponseSchema, portfolioWire(rows));
    },

    [VULN_PORTFOLIO]: async (req: { projects: string[] }) => {
      const res = await call(vulnBase, VULN_PORTFOLIO, req);
      type Counts = Record<"critical" | "high" | "medium" | "low" | "negligible" | "unknown", number>;
      const totals = res.totals as unknown as { counts: Counts; inProdCounts: Counts; projectsWithData: number };
      for (const row of res.projects as unknown as { project: string; hasData: boolean; counts: Counts; inProdCounts: Counts }[]) {
        const findings = VULNS[row.project];
        if (!findings || row.hasData) continue;
        const [critical, high, medium] = findings;
        row.hasData = true;
        Object.assign((row as unknown as { coverage: object }).coverage, { artifacts: 3, withSbom: 3, scanned: 3 });
        row.counts = { ...row.counts, critical, high, medium };
        row.inProdCounts = { ...row.inProdCounts, critical, high, medium };
        totals.inProdCounts = { ...totals.inProdCounts, critical: totals.inProdCounts.critical + critical, high: totals.inProdCounts.high + high, medium: totals.inProdCounts.medium + medium };
        totals.counts = { ...totals.counts, critical: totals.counts.critical + critical, high: totals.counts.high + high, medium: totals.counts.medium + medium };
        totals.projectsWithData += 1;
        const covered = (totals as unknown as { coverage: { artifacts: number; withSbom: number; scanned: number } }).coverage;
        if (covered) Object.assign(covered, { artifacts: covered.artifacts + 3, withSbom: covered.withSbom + 3, scanned: covered.scanned + 3 });
      }
      return res;
    },

    [PROJECT_COST]: async (req: { projectId: string }) => {
      const extra = EXTRA_BY_APP.get(req.projectId);
      if (!extra) return call(billingBase, PROJECT_COST, req);
      const ledger = await call(billingBase, PROJECT_COST, { ...req, projectId: "ledger" });
      return { ...fields(ledger), monthToDate: { ...fields(ledger.monthToDate), usdNanos: BigInt(Math.round(extra.costUsd * 1e9)) } };
    },

    // Runs across projects: shop's, and each extra's mirror of its newest, newest first.
    [LIST_RUNS]: async (req: { project?: string; projects?: string[]; pageSize?: number; pageToken?: string }) => {
      const res = await call(testsBase, LIST_RUNS, req);
      const shop = (res.runs as AnyMessage[]) ?? [];
      if (req.project || req.pageToken) return res;
      const theirs = namedExtras(req, RUNS).flatMap(([project, t]) =>
        shop.slice(0, t.runs).map((run, i) => ({
          ...fields(run),
          runId: `${project}-${String(run.runId)}`,
          project,
          gitCommit: sha(`${project}-${Math.floor(i / 3)}`),
          createdAt: earlier(run.createdAt, t.offsetMs),
          startedAt: earlier(run.startedAt, t.offsetMs),
          finishedAt: earlier(run.finishedAt, t.offsetMs),
        })),
      );
      const runs = [...shop, ...theirs].sort((a, b) => secondsOf(b.createdAt) - secondsOf(a.createdAt)).slice(0, req.pageSize || 50);
      return { ...fields(res), runs, totalCount: BigInt(Number(res.totalCount ?? 0) + theirs.length) };
    },

    // Flaky tests across projects: shop's, and the extras' share of them, by flake rate.
    [LIST_FLAKY]: async (req: { project?: string; projects?: string[]; pageToken?: string }) => {
      const res = await call(testsBase, LIST_FLAKY, req);
      const shop = (res.tests as AnyMessage[]) ?? [];
      if (req.project || req.pageToken) return res;
      const theirs = namedExtras(req, RUNS).flatMap(([project, t]) =>
        shop.slice(0, t.flaky).map((flake) => {
          const test = flake.test as AnyMessage;
          return { ...fields(flake), project, score: Number(flake.score) * 0.8, test: { ...fields(test), id: `${project}-${String(test.id)}` } };
        }),
      );
      return { ...fields(res), tests: [...shop, ...theirs].sort((a, b) => Number(b.score) - Number(a.score)) };
    },

    // Changes across projects: shop's, and each extra's in its prod.
    [LIST_CHANGES]: async (req: { environmentId?: string; projects?: string[] }) => {
      const res = await call(changesBase, LIST_CHANGES, req);
      const shop = (res.changes as AnyMessage[]) ?? [];
      if (req.environmentId || shop.length === 0) return res;
      const theirs = namedExtras(req, CHANGES).flatMap(([project, keys]) =>
        keys.map(([changeKey, description], i) => {
          const from = shop[i % shop.length]!;
          return { ...fields(from), id: `chg-${project}-${changeKey}`, key: changeKey, description, project, environmentId: EXTRA_BY_APP.get(project)!.envId };
        }),
      );
      return { ...fields(res), changes: [...shop, ...theirs] };
    },

    // Usage by project: shop's hosted points, and each extra's share of them.
    [ORG_USAGE]: async (req: { groupBy?: OrganizationUsageGroupBy }) => {
      const res = await call(billingBase, ORG_USAGE, req);
      if (req.groupBy !== OrganizationUsageGroupBy.PROJECT) return res;
      const points = (res.points as AnyMessage[]) ?? [];
      const theirs = Object.entries(USAGE_SCALE).flatMap(([project, shares]) =>
        points.flatMap((point) => {
          const share = point.groupKey === "shop" ? shares[String(point.category)] : undefined;
          if (share === undefined) return [];
          const nanos = (v: unknown) => (typeof v === "bigint" ? BigInt(Math.round(Number(v) * share)) : v);
          return [{ ...fields(point), groupKey: project, groupLabel: project, actualChargesUsdNanos: nanos(point.actualChargesUsdNanos), listEquivalentUsdNanos: nanos(point.listEquivalentUsdNanos) }];
        }),
      );
      return { ...fields(res), points: [...points, ...theirs] };
    },

    // A built-in dashboard of an extra: the standard spec, as forge generated shop's.
    [GET_DASHBOARD]: (req: { ref?: { projectId?: string; source?: DashboardSource } }) => {
      const projectId = req.ref?.projectId;
      const extra = !!projectId && EXTRA_BY_APP.has(projectId) && req.ref?.source === DashboardSource.BUILTIN;
      return call(dashboardsBase, GET_DASHBOARD, extra ? { ...req, ref: { ...req.ref, projectId: "shop", source: DashboardSource.GENERATED } } : req);
    },
  };
}

/** The overlay: built when it is selected, after the pack clock is pinned. */
export function overviewPortfolioOverlay(): FixturePack {
  const services = [ProjectService, DeployService, ObservabilityService, IssuesService, TestsService, VulnerabilityService, BillingService, ChangesService, DashboardService];
  const handlers = overviewHandlers();
  // Each answer completed as its rpc's response message, each request read as a message.
  const answered = Object.assign({}, ...services.map((service) => completed(service, Object.fromEntries(Object.entries(handlers).filter(([k]) => k.startsWith(`${service.typeName}/`))))));
  return defineFixturePack({ name: "overview-portfolio", scenario: withMessageRequests(answered, services) });
}
