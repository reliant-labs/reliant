// Copyright (c) 2026 Reliant Labs

/**
 * WHAT A PAGE OVER "ALL" COSTS (reliant#4623 review, finding 9): the console
 * over every project (`?projects=all`) of an org with 20 deployed apps is read
 * at most APP_SET_MAX of them (hooks/appSet.tsx), and a page over that set
 * must not cost a request per member per read. Counted at the fixture
 * transport, from the first render until the page has settled.
 *
 * The world is built here from multiAppScenario (fixtures/shop/multiApp.ts):
 * 20 apps `app01`…`app20`, each the shop story under its own name and id
 * prefix, all in the org's catalog.
 */

import { act, render, screen, waitFor } from "@testing-library/react";
import { useRouterState } from "@tanstack/react-router";
import type { Interceptor } from "@connectrpc/connect";
import type { ReactNode } from "react";
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import { ListProjectsResponseSchema, ListProjectsWithAppsResponseSchema, ProjectService } from "@/gen/reliant/v1/project_pb";
import { ProjectGroupService } from "@/gen/reliant/v1/project_group_pb";
import { SHOP_SERVE } from "@/fixtures/shop";
import { shopAppPack } from "@/fixtures/shop/app";
import { serve } from "@/fixtures/shop/handlers/serve";
import { multiAppScenario, type GroupApp } from "@/fixtures/shop/multiApp";
import { DATA_ANCHOR, packJson } from "@/fixtures/shop/packJson";
import { DAY, DEMO_ORG, HOUR } from "@/fixtures/shop/shopStory";
import { APP_USER, shopProject } from "@/fixtures/shop/workspace";
import { defineFixturePack } from "@/fixtures/transport";
import { APP_SET_MAX } from "@/hooks/appSet";
import { usePublishShellScope, useShellProject } from "@/components/Layout/sidebar/shellProject";

import { ConsoleFixturePreview } from "../../__preview__/ConsoleFixturePreview";
import { stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const WAIT = { timeout: 30_000 };

const APP_COUNT = 20;
const NAMES = Array.from({ length: APP_COUNT }, (_, i) => `app${String(i + 1).padStart(2, "0")}`);
const APPS: GroupApp[] = NAMES.map((app, i) => ({ app, prefix: `${app}_`, traffic: 1, incident: i === 0 }));
const projectId = (name: string) => `rq-proj-${name}`;
const at = (ago: number) => new Date(DATA_ANCHOR - ago).toISOString();

function project(name: string, i: number) {
  return {
    id: projectId(name),
    userId: APP_USER.id,
    name,
    path: `/home/alex/code/${name}`,
    isGitRepo: true,
    defaultBranch: "main",
    createdAt: at(60 * DAY),
    updatedAt: at(HOUR),
    lastActive: at((i + 1) * HOUR),
    remoteUrl: `https://github.com/acme/${name}.git`,
    isForge: true,
    forgeProjectName: name,
    orgId: DEMO_ORG,
    tags: [],
  };
}

function catalogRow(name: string, i: number) {
  return {
    project: { ...project(name, i), viewerAccess: false },
    repos: [{ id: `r-${name}`, name, relativePath: "", remote: `github.com/acme/${name}` }],
    apps: [
      {
        name,
        repoId: `r-${name}`,
        subpath: "",
        link: "PROJECT_APP_LINK_SOURCE",
        hosted: {
          name,
          createdAt: at(50 * DAY),
          environments: ["dev", "staging", "prod"],
          hasStaticSite: false,
          lastDeployedAt: at((i + 1) * HOUR),
          sources: [{ remote: `github.com/acme/${name}`, subpath: "", commit: "9c2e41d07a3f", lastSeenAt: at((i + 1) * HOUR) }],
          warning: "",
        },
      },
    ],
    checkouts: [],
  };
}

const catalog = () => packJson(ListProjectsWithAppsResponseSchema, { orgId: DEMO_ORG, hostedAppsState: "HOSTED_APPS_STATE_OK", projects: NAMES.map(catalogRow), unlinkedApps: [] });

const PACK = defineFixturePack({
  name: "requests-20-apps",
  extends: [
    shopAppPack({ org: DEMO_ORG }),
    defineFixturePack({ name: "requests-20-apps-console", scenario: () => multiAppScenario(APPS) }),
    defineFixturePack({
      name: "requests-20-apps-catalog",
      scenario: {
        ...serve(ProjectService, {
          listProjectsWithApps: catalog,
          listProjects: () => packJson(ListProjectsResponseSchema, { projects: NAMES.map(project), total: NAMES.length }),
          getProject: (req, defaults) => {
            const row = catalog().projects.find((candidate) => candidate.project?.id === req.projectId);
            return row ? { project: row.project } : defaults.getProject(req);
          },
          listProjectTags: () => ({ tags: [] }),
        }),
        ...serve(ProjectGroupService, { listProjectGroups: () => ({ groups: [] }) }),
      },
    }),
  ],
});

/** Every call the transport answered: `Service/Method` and its request. */
interface Call {
  method: string;
  message: Record<string, unknown>;
}
let calls: Call[] = [];
const counting: Interceptor = (next) => (req) => {
  calls.push({ method: `${req.method.parent.name}/${req.method.name}`, message: (req.stream ? {} : req.message) as unknown as Record<string, unknown> });
  return next(req);
};
const SERVE = { ...SHOP_SERVE, interceptors: [counting] };
const FOCUS = { ...shopProject(), id: projectId("app01"), name: "app01", forgeProjectName: "app01" };

/** The shell's scope from the URL, published as the app's shell does (groupHarness.tsx's ScopeFrame). */
function ScopeFrame({ children }: { children: ReactNode }) {
  const { pathname, search } = useRouterState({ select: (state) => ({ pathname: state.location.pathname, search: state.location.search as Record<string, unknown> }) });
  usePublishShellScope(useShellProject(pathname, search), search);
  return <>{children}</>;
}

/** Resolves once no call has been made for `quietMs`. */
async function settled(quietMs = 2_000) {
  let seen = -1;
  await waitFor(
    async () => {
      const now = calls.length;
      await new Promise((resolve) => setTimeout(resolve, quietMs));
      if (seen !== now || calls.length !== now) {
        seen = calls.length;
        throw new Error(`still reading (${calls.length} calls)`);
      }
    },
    { timeout: 60_000, interval: 50 },
  );
}

function tally(list: readonly Call[]): string {
  const counts = new Map<string, number>();
  for (const call of list) counts.set(call.method, (counts.get(call.method) ?? 0) + 1);
  return [...counts].sort((a, b) => b[1] - a[1]).map(([method, n]) => `${n}× ${method}`).join("\n");
}

const count = (list: readonly Call[], method: string, where: (message: Record<string, unknown>) => boolean = () => true) =>
  list.filter((call) => call.method === method && where(call.message)).length;

/** How many of the Releases table's rows the test's viewport shows. */
const VIEWPORT_ROWS = 8;

/**
 * jsdom lays nothing out, so this is the viewport (IntersectionObserver): the
 * Releases table's first VIEWPORT_ROWS observed rows are on screen, the rest
 * below the fold until `scrollAll`; anything else observed is on screen.
 */
class ViewportObserver {
  static belowFold: ViewportObserver[] = [];
  static tableRows = 0;
  private done = false;
  private readonly callback: IntersectionObserverCallback;
  constructor(callback: IntersectionObserverCallback) {
    this.callback = callback;
  }
  observe(element: Element) {
    const row = !!element.closest('[data-testid="releases-table"]');
    if (row && ++ViewportObserver.tableRows > VIEWPORT_ROWS) ViewportObserver.belowFold.push(this);
    else this.show();
  }
  show() {
    queueMicrotask(() => {
      if (!this.done) this.callback([{ isIntersecting: true } as IntersectionObserverEntry], this as unknown as IntersectionObserver);
    });
  }
  unobserve() {}
  disconnect() {
    this.done = true;
  }
  takeRecords() {
    return [];
  }
  static scrollAll() {
    for (const observer of ViewportObserver.belowFold.splice(0)) observer.show();
  }
}

/** The console's `page` over every project, read until it settles: the calls it made, and the release rows it drew. */
async function readPage(page: string, ready: string, then?: () => Promise<void>): Promise<{ calls: Call[]; releaseRows: number; afterwards: Call[] }> {
  calls = [];
  ViewportObserver.belowFold = [];
  ViewportObserver.tableRows = 0;
  const view = render(<ConsoleFixturePreview path={`/forge/p/app01${page ? `/${page}` : ""}?projects=all&env=prod`} pack={PACK} serve={SERVE} project={FOCUS} frame={ScopeFrame} />);
  await screen.findByTestId(ready, {}, WAIT);
  await settled();
  const made = [...calls];
  const releaseRows = document.querySelectorAll('[data-testid^="release-row-"]').length;
  console.info(`[requests] ${page || "overview"}: ${made.length}\n${tally(made)}`);
  let afterwards: Call[] = [];
  if (then) {
    calls = [];
    await then();
    await settled();
    afterwards = [...calls];
  }
  view.unmount();
  return { calls: made, releaseRows, afterwards };
}

/** The set the console reads: APP_SET_MAX of the org's 20 apps. */
const MEMBERS = APP_SET_MAX;

/**
 * Reads that are one per member ENVIRONMENT by necessity: they name one
 * environment id and have no plural (DeployService.GetStatus,
 * ListPromotions.environment_id). Every member here has dev, staging, prod.
 */
const PER_MEMBER_ENV = new Set(["DeployService/GetStatus", "DeployService/ListPromotions"]);

/**
 * The Releases list's Tests column reads each release row on screen
 * (GetReleaseTests names one release; ReleaseTestsColumn.tsx), a row or two
 * ahead of the fold, and the newest release, which decides whether the column
 * shows even when the scope's filter hides its row.
 */
const PER_VISIBLE_ROW = new Set(["TestsService/GetReleaseTests"]);
const VISIBLE_ROW_READS = VIEWPORT_ROWS + 2;

/**
 * What every page over the set holds to (finding 9 of reliant#4623's review):
 *
 *   ListReleases      ONE read of the set's releases (ListReleases.projects),
 *                     never one per member;
 *   GetLiveView       at most one per member: it names one project
 *                     (GetLiveView.projects is a backend ask);
 *   GetServiceSignals the nav's "does anything send profiles" is one read;
 *   ListTraces        the Overview's latency tile is one read (and the
 *                     Overview's other trace read);
 *   GetTestPortfolio  the nav's Tests badge is one read of every member, and
 *   GetTestSummary    the summary of the member it takes the policy from;
 *   any other read    at most one per member, except the per-environment and
 *                     per-visible-row reads above. Nothing is read for the
 *                     console's own app alone while the URL's projects
 *                     resolve (consoleAppSet.tsx useSetResolving).
 */
function expectBounded(made: readonly Call[]) {
  const why = tally(made);
  const several = (message: Record<string, unknown>) => ((message.projects as string[] | undefined) ?? []).length > 1;
  expect(count(made, "DeployService/ListReleases", several), why).toBe(1);
  expect(count(made, "DeployService/ListReleases", (message) => !several(message)), why).toBe(0);
  expect(count(made, "DeployService/GetLiveView"), why).toBeLessThanOrEqual(MEMBERS);
  expect(count(made, "ObservabilityService/GetServiceSignals"), why).toBeLessThanOrEqual(1);
  expect(count(made, "ObservabilityService/ListTraces"), why).toBeLessThanOrEqual(2);
  expect(count(made, "TestsService/GetTestPortfolio"), why).toBeLessThanOrEqual(1);
  expect(count(made, "TestsService/GetTestSummary"), why).toBeLessThanOrEqual(1);
  for (const method of new Set(made.map((call) => call.method))) {
    const n = count(made, method);
    if (PER_MEMBER_ENV.has(method)) expect(n, `${method}\n${why}`).toBeLessThanOrEqual(MEMBERS * 3);
    else if (PER_VISIBLE_ROW.has(method)) expect(n, `${method}\n${why}`).toBeLessThanOrEqual(VISIBLE_ROW_READS);
    else expect(n, `${method}\n${why}`).toBeLessThanOrEqual(MEMBERS);
  }
}

/**
 * The total, ratcheted at what the pages cost once finding 9's fixes landed
 * (2026-12-16; before them: Overview 241, Releases 203). What is left is per
 * member or per member environment for want of a plural read: GetLiveView,
 * GetAppDeletion, GetVulnerabilitySummary, ListDashboards, ListDeployAttempts
 * (one project each), GetStatus and ListPromotions (one environment each),
 * and on Releases a GetReleaseTests per release row on screen. Lower it when
 * one of those gets a plural read; never raise it.
 */
const RATCHET = { overview: 160, releases: 80 };

describe("a page over every project of a 20-app org costs a bounded number of requests", () => {
  beforeAll(() => {
    stubResizeObserver();
    vi.stubGlobal("IntersectionObserver", ViewportObserver);
  });
  afterAll(() => vi.unstubAllGlobals());
  afterEach(() => {
    calls = [];
  });

  it("Overview", async () => {
    const { calls: made } = await readPage("", "overview");
    expectBounded(made);
    expect(made.length, tally(made)).toBeLessThanOrEqual(RATCHET.overview);
  }, 180_000);

  it("Releases: the rows on screen have their tests read, each in the member that cut it, by the version it knows", async () => {
    const { calls: made, releaseRows, afterwards } = await readPage("releases", "console-releases", async () => {
      await act(async () => ViewportObserver.scrollAll());
    });
    expectBounded(made);
    expect(made.length, tally(made)).toBeLessThanOrEqual(RATCHET.releases);
    expect(releaseRows).toBeGreaterThan(VISIBLE_ROW_READS);
    const members = new Set(NAMES.slice(0, MEMBERS));
    const asked = made.filter((call) => call.method === "TestsService/GetReleaseTests").map((call) => ({ project: String(call.message.project), version: String(call.message.version) }));
    expect(asked.length).toBeGreaterThan(1);
    for (const read of asked) {
      expect(members.has(read.project), read.project).toBe(true);
      expect(read.version, read.project).not.toContain("/");
    }
    // Rows of several members are on screen: each read in its own member, not the console's app.
    expect(new Set(asked.map((read) => read.project)).size).toBeGreaterThan(1);
    // Scrolled to, the rest are read: every row once.
    const later = afterwards.filter((call) => call.method === "TestsService/GetReleaseTests");
    expect(asked.length + later.length).toBeGreaterThanOrEqual(releaseRows);
    expect(asked.length + later.length).toBeLessThanOrEqual(releaseRows + 1);
  }, 180_000);
});
