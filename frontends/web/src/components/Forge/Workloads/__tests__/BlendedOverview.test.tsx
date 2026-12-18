// Copyright (c) 2026 Reliant Labs

/**
 * The blended Overview (dev-docs/design/group-console.md, "The blended
 * Overview"): every shown app at once in the one-app Overview's layout. Its
 * "Needs attention" is ONE list across the apps, worst first, each row tagged
 * and carrying its own app's rollback (the probe runs in that app's console
 * context), the apps' Tests rows collapsed into one amber row; the
 * environment strip has a cell per app; the group's requests are one read
 * with a per-app breakdown under it; a version shipped to several apps is one
 * release; `?only=` narrows; the apps left out are named; and nothing asks to
 * "select one project".
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, RouterProvider } from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { ObsScope } from "@/services/controlPlane/observability/types";

const spies = vi.hoisted(() => ({ rollback: { shop: vi.fn<(target: unknown) => void>(), blog: vi.fn<(target: unknown) => void>() } }));

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("../../../Layout/shellScopeNav", () => ({ navigateWithShellScope: vi.fn() }));
vi.mock("../../../Layout/sidebar/shellProject", () => ({
  useShellLastPick: (select: (state: { set: (key: string) => void }) => unknown) => select({ set: vi.fn() }),
  useShellSeveral: () => ({ mode: null, rows: [] }),
  sectionsAppOf: () => null,
  deployedAppOf: () => null,
}));
vi.mock("@/fixtures/scope", () => ({ AppScopeProvider: ({ children }: { children: React.ReactNode }) => <>{children}</> }));

// The org-wide read: shop and blog live in prod, docs deployed nowhere.
vi.mock("@/hooks/apps-queries", () => {
  const env = (app: string, release: string) => ({
    id: `${app}-prod`,
    name: "prod",
    preview: false,
    verdict: "converged",
    release,
    deployedAt: "2026-12-01T00:00:00Z",
    links: [],
    loading: false,
    unread: false,
  });
  const apps = [
    { name: "shop", envs: [env("shop", "v1.2.0")], previews: 0, lastDeployedAt: "2026-12-01T00:00:00Z" },
    { name: "blog", envs: [env("blog", "v2.0.0")], previews: 0, lastDeployedAt: "2026-12-02T00:00:00Z" },
  ];
  return { useApps: () => ({ apps, loading: false }) };
});

// Each app's console context, as the fan-out builds it: the probe sees its own app.
vi.mock("../../Console/severalProjectSections", async () => {
  const { useMemo } = await import("react");
  return {
    useProjectConsoleValue: (project: { app: string }, page: unknown) => {
      const value = useMemo(
        () => ({ forgeProject: project.app, projectId: `pid-${project.app}`, page, env: "prod", setEnv: () => {}, roster: {}, href: () => "" }),
        [project.app, page]
      );
      return { value, listed: true, settled: true };
    },
  };
});

// The per-app reads. "Needs attention" is read from the console context the probe runs in.
vi.mock("../blend/overviewProbes", async () => {
  const { useForgeConsole } = await import("../../Console/consoleContext");
  const item = (key: string, kind: "alert" | "workload", subject: string, tone: "warning" | "danger") => ({
    key,
    kind,
    tone,
    subject,
    what: kind === "alert" ? "firing" : "crash-looping",
    envName: "prod",
    detail: "since 5m",
    workload: kind === "alert" ? null : subject,
  });
  const envs = (app: string, release: string) => [{ id: `${app}-prod`, name: "prod", release, promotedAt: new Date(Date.now() - 60_000).toISOString(), promotedBy: "", preview: false, placed: true, declared: [] }];
  const attention = (app: string, items: unknown[], release: string, previous: string) => ({
    items,
    envs: envs(app, release),
    loading: false,
    failed: false,
    rollback: { targets: new Map([["prod", { env: "prod", current: release, previous }]]), onRollback: (target: unknown) => spies.rollback[app as "shop" | "blog"](target), blockedReason: null },
    dialog: null,
  });
  const ATTENTION: Record<string, unknown> = {
    shop: attention("shop", [item("alert-cpu", "alert", "CPUHigh", "warning"), item("w-api", "workload", "api", "danger")], "v1.2.0", "v1.1.0"),
    blog: attention("blog", [item("w-worker", "workload", "worker", "warning")], "v2.0.0", "v1.9.0"),
  };
  const signals = (requests: number, errors: number, p95: number) => ({
    requests,
    errors,
    p95,
    redLoading: false,
    redFailed: false,
    deploys: [],
    services: [],
    servicesAttention: 0,
    servicesLoading: false,
  });
  const SIGNALS: Record<string, unknown> = { shop: signals(1000, 10, 120), blog: signals(5000, 0, 80) };
  const RELEASES = {
    data: [
      { project: "blog", version: "v2.0.0", createdAt: "2026-12-02T00:00:00Z", subject: "blog post", author: "ana" },
      { project: "other", version: "v9.0.0", createdAt: "2026-12-02T00:00:00Z", subject: "", author: "" },
      { project: "shop", version: "v1.3.0", createdAt: "2026-12-01T00:00:00Z", subject: "cart", author: "bo" },
      { project: "shop", version: "v1.0.0", createdAt: "2026-11-01T00:00:00Z", subject: "shared lib", author: "bo" },
      { project: "blog", version: "v1.0.0", createdAt: "2026-11-01T00:00:00Z", subject: "shared lib", author: "bo" },
    ],
    isLoading: false,
    error: null,
  };
  // The same flaky test in both apps: ONE row on the page.
  const flaky = (name: string) => ({ items: [{ key: "tests/flaky-recent", tone: "warning", subject: "1 flaky test", what: "flaked this week", detail: name, href: "/", tests: [name] }] });
  const TESTS: Record<string, unknown> = { shop: flaky("TestCheckout"), blog: flaky("TestPublish") };
  return {
    useAppAttention: () => ATTENTION[useForgeConsole().forgeProject],
    useAppSignals: (app: { app: string }) => SIGNALS[app.app],
    useAppTestsAttention: (app: { app: string }) => TESTS[app.app],
    useReleasesAcross: () => RELEASES,
    useBlendRange: () => "24h",
  };
});

const reads = vi.hoisted(() => ({ strip: [] as (ObsScope | null)[] }));
vi.mock("../../Observability/Home/HealthStrip", () => ({
  HealthStrip: ({ scope, beside }: { scope: ObsScope | null; beside?: React.ReactNode }) => {
    reads.strip.push(scope);
    return <div data-testid="health-strip">{beside}</div>;
  },
}));
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: "org-1" }),
  useAlerts: () => ({ data: [{ state: "firing", envId: "shop-prod", rule: "CPUHigh" }] }),
}));
vi.mock("@/hooks/test-queries", () => {
  const row = (project: string, percent: number, passRate: number) => ({
    project,
    hasRuns: true,
    branch: "main",
    latest: { coverage: { combined: { percent } } },
    coverage: [],
    passRate,
    passRateRuns: 10,
    suspected: 0,
    flaky: 0,
    quarantined: 0,
    lastRun: null,
  });
  const data = { projects: [row("shop", 71.4, 0.95), row("blog", 50, 1)], totals: {}, truncated: false };
  return { useTestPortfolio: () => ({ data, error: null, isLoading: false, capped: false }) };
});
vi.mock("../../Tests/testsModel", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../Tests/testsModel")>()),
  headlineCoverage: (report: { coverage: { combined: { percent: number } } } | null) => (report ? { percent: report.coverage.combined.percent, delta: null, lanes: [] } : null),
}));
vi.mock("../../Observability/AskReliant/AskReliant", () => ({
  AskReliantMenu: ({ label, forgeProject }: { label: string; forgeProject?: string }) => <button type="button">{`${label} in ${forgeProject}`}</button>,
}));

const { BlendedOverviewPage } = await import("../blend/BlendedOverview");
const { ProjectsOverviewPage } = await import("../../Console/ProjectsOverview");

const APPS = [
  { key: "p1", name: "Shop", app: "shop", deployed: true },
  { key: "p2", name: "Blog", app: "blog", deployed: true },
  { key: "p3", name: "Docs", app: "docs", deployed: false },
];

function renderAt(path: string, mode: "many" | "all" = "many") {
  const root = createRootRoute();
  const page = createRoute({
    getParentRoute: () => root,
    path: "/forge/p/$project",
    component: () => <BlendedOverviewPage page={{ kind: "overview" }} apps={APPS} mode={mode} />,
  });
  const router = createRouter({ routeTree: root.addChildren([page]), history: createMemoryHistory({ initialEntries: [path] }) });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  );
}

beforeEach(() => {
  reads.strip.length = 0;
  spies.rollback.shop.mockClear();
  spies.rollback.blog.mockClear();
});
afterEach(cleanup);

describe("the blended Overview", () => {
  it("lists every app's attention items in ONE list, worst first, each tagged with its app", async () => {
    renderAt("/forge/p/shop");
    const list = await screen.findByTestId("overview-attention");
    const rows = within(list).getAllByRole("listitem");
    // Broken first (the crash loop), then what is firing, then what is degraded, across apps; the tests last.
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual(["attention-shop-w-api", "attention-shop-alert-cpu", "attention-blog-w-worker", "attention-tests/flaky"]);
    expect(within(rows[0]!).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(within(rows[2]!).getByTestId("app-tag-blog")).toBeInTheDocument();
    expect(within(rows[2]!).getByTestId("app-tag-blog")).toHaveAttribute("href", "/forge/p/blog?env=prod");
    // Ask Reliant asks about the row's own app.
    expect(within(rows[2]!).getByRole("button", { name: "Ask Reliant about worker in blog" })).toBeInTheDocument();
    // The same flaky test in both apps is ONE amber row, both apps' marks on it, opening the group's flaky tests.
    const tests = rows[3]!;
    expect(tests).toHaveTextContent("Flaky tests in 2 apps");
    expect(tests).toHaveTextContent("TestCheckout +1");
    expect(tests).toHaveAttribute("data-tone", "warning");
    expect(within(tests).getByTestId("app-mark-shop")).toBeInTheDocument();
    expect(within(tests).getByTestId("app-mark-blog")).toBeInTheDocument();
    expect(within(tests).getByRole("link", { name: /Flaky tests/ })).toHaveAttribute("href", "/forge/p/shop/tests/flaky?state=flaky");
    expect(screen.getByTestId("overview-header")).toHaveTextContent("3 need attention");
  });

  it("keeps a row's title whole before its facts, and its facts on the same line", async () => {
    renderAt("/forge/p/shop?env=all");
    const row = await screen.findByTestId("attention-blog-w-worker");
    // JSDOM has no layout: assert the width contract, not fabricated boxes.
    // The title keeps 12rem before anything gives; the facts take what is
    // left of the line and say the whole of it on hover.
    expect(within(row).getByRole("link", { name: "worker crash-looping" })).toHaveClass("min-w-48", "truncate");
    const facts = within(row).getByTestId("attention-facts-blog-w-worker");
    expect(facts).toHaveClass("min-w-0", "flex-1", "truncate");
    expect(facts).toHaveAttribute("title", expect.stringMatching(/^prod · since 5m · started .* after v2\.0\.0$/));
    expect(within(row).getByTestId("attention-env-blog-w-worker")).toHaveTextContent("prod");
    const suspect = within(row).getByTestId("attention-suspect-blog-w-worker");
    expect(within(suspect).getByRole("link", { name: "v2.0.0" })).toBeInTheDocument();
    expect(within(row).getByRole("button", { name: "Ask Reliant about worker in blog" })).toBeInTheDocument();
    await userEvent.click(within(row).getByTestId("attention-rollback-blog-w-worker"));
    expect(spies.rollback.blog).toHaveBeenCalledWith({ env: "prod", current: "v2.0.0", previous: "v1.9.0" });
  });

  it("rolls each row back through its own app's targets and promote flow", async () => {
    const user = userEvent.setup();
    renderAt("/forge/p/shop");
    const blog = await screen.findByTestId("attention-blog-w-worker");
    const button = within(blog).getByTestId("attention-rollback-blog-w-worker");
    // The whole name on a wide row; "Roll back…" under 720px of row. Its accessible name is always whole.
    expect(button).toHaveTextContent("Roll back prod to v1.9.0");
    expect(button).toHaveAccessibleName("Roll back prod to v1.9.0");
    await user.click(button);
    expect(spies.rollback.blog).toHaveBeenCalledWith({ env: "prod", current: "v2.0.0", previous: "v1.9.0" });
    expect(spies.rollback.shop).not.toHaveBeenCalled();
    expect(within(screen.getByTestId("attention-shop-w-api")).getByTestId("attention-rollback-shop-w-api")).toHaveTextContent("Roll back prod to v1.1.0");
  });

  it("draws one environment cell per app, each opening that app's Overview", async () => {
    renderAt("/forge/p/shop");
    const shop = await screen.findByTestId("overview-env-shop");
    expect(shop).toHaveTextContent("Healthy");
    expect(shop).toHaveTextContent("v1.2.0");
    expect(shop).toHaveAttribute("href", "/forge/p/shop?env=prod");
    expect(within(shop).getByTestId("app-tag-shop")).toBeInTheDocument();
    expect(screen.getByTestId("overview-env-blog")).toHaveTextContent("v2.0.0");
  });

  it("reads the group's requests once, then breaks them down by app, busiest first", async () => {
    renderAt("/forge/p/shop");
    await screen.findByTestId("overview-requests-by-app");
    expect(reads.strip.at(-1)).toEqual({ orgId: "org-1", projectIds: ["blog", "shop"], envIds: ["blog-prod", "shop-prod"], filters: [] });
    // Beside the strip's chart, not a band of its own under it.
    expect(screen.getByTestId("health-strip")).toContainElement(screen.getByTestId("overview-by-app"));
    const rows = within(screen.getByTestId("overview-requests-by-app")).getAllByTestId(/^overview-requests-/);
    expect(rows.map((row) => row.getAttribute("data-testid"))).toEqual(["overview-requests-blog", "overview-requests-shop"]);
    const shop = screen.getByTestId("overview-requests-shop");
    expect(shop).toHaveTextContent("1k");
    expect(shop).toHaveTextContent("1%");
    expect(shop).toHaveTextContent("120ms");
    // The CPUHigh alert fires in shop's prod.
    expect(shop.lastElementChild).toHaveTextContent("1");
    expect(screen.getByTestId("overview-requests-blog").lastElementChild).toHaveTextContent("0");
  });

  it("names no project for every project: the org, narrowed by the shown environments", async () => {
    renderAt("/forge/p/shop", "all");
    await screen.findByTestId("overview-requests-by-app");
    expect(reads.strip.at(-1)).toEqual({ orgId: "org-1", envIds: ["blog-prod", "shop-prod"], filters: [] });
  });

  it("puts the rail's releases and tests across the apps, each version once", async () => {
    renderAt("/forge/p/shop");
    const releases = await screen.findByTestId("overview-recent-releases");
    expect(within(releases).getByTestId("overview-release-blog-v2.0.0")).toHaveTextContent("live in prod");
    expect(within(releases).getByTestId("overview-release-shop-v1.3.0")).toHaveTextContent("not live");
    // A release of an app not on the page is not listed.
    expect(within(releases).queryByText("v9.0.0")).toBeNull();
    // v1.0.0 shipped to both apps: ONE row, both apps' marks, newest app first.
    expect(within(releases).getAllByText("v1.0.0")).toHaveLength(1);
    const shared = within(releases).getByTestId("overview-release-v1.0.0");
    expect(within(shared).getByTestId("app-mark-shop")).toBeInTheDocument();
    expect(within(shared).getByTestId("app-mark-blog")).toBeInTheDocument();
    expect(within(shared).getByTestId("overview-release-v1.0.0-live")).toHaveAttribute("title", "Shop: not live · Blog: not live");
    const tests = screen.getByTestId("overview-tests-shop");
    expect(tests).toHaveTextContent("71.4%");
    expect(tests).toHaveTextContent("95.0%");
    expect(within(tests).getByTestId("app-tag-shop")).toHaveAttribute("href", "/forge/p/shop/tests");
  });

  it("narrows to the app ?only= names", async () => {
    renderAt("/forge/p/shop?only=blog");
    const list = await screen.findByTestId("overview-attention");
    expect(within(list).getAllByRole("listitem").map((row) => row.getAttribute("data-testid"))).toEqual(["attention-blog-w-worker", "attention-tests/flaky"]);
    // One app shown: the tests row names no app.
    expect(screen.getByTestId("attention-tests/flaky")).toHaveTextContent(/^Flaky testsTestPublish$/);
    expect(screen.queryByTestId("overview-env-shop")).toBeNull();
    expect(screen.getByTestId("blend-facts")).toHaveTextContent("One app in prod");
    expect(reads.strip.at(-1)).toMatchObject({ projectIds: ["blog"], envIds: ["blog-prod"] });
  });

  it("is the one app's Overview when one app is shown: no app tags, no one-row breakdown by app", async () => {
    renderAt("/forge/p/shop?only=blog");
    const row = await screen.findByTestId("attention-blog-w-worker");
    expect(within(row).getByTestId("attention-rollback-blog-w-worker")).toHaveTextContent("Roll back prod to v1.9.0");
    await screen.findByTestId("overview-release-blog-v2.0.0");
    // The header names the app; nothing else on the page repeats it.
    expect(within(screen.getByTestId("blended-overview")).queryAllByTestId(/^app-tag-/).filter((tag) => !tag.closest("[data-testid='overview-header']"))).toEqual([]);
    expect(screen.queryByTestId("overview-requests-by-app")).toBeNull();
    // The environment's cell is headed by the environment, as on the one-app Overview.
    expect(screen.getByTestId("overview-env-blog")).toHaveTextContent("prod");
  });

  it("names the undeployed app on its pill, and never asks to select one project", async () => {
    renderAt("/forge/p/shop");
    // A muted pill that says so (Console/severalProjects.tsx ProjectFilter), not a notes line repeating it.
    expect(await screen.findByTestId("project-filter-docs")).toHaveAccessibleDescription("Not deployed");
    expect(screen.queryByTestId("blend-notes")).toBeNull();
    expect(screen.queryByText(/select one project/i)).toBeNull();
    expect(screen.queryByText(/choose a project/i)).toBeNull();
  });

  it("is what the registry's ProjectsOverviewPage names", () => {
    expect(ProjectsOverviewPage).toBe(BlendedOverviewPage);
  });
});
