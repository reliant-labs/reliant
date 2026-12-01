// Copyright (c) 2025 Reliant Labs

/**
 * The demo shell (demo.reliantlabs.io): its route module boots the tour into
 * memory-only storage; every path it has no page for lands on the sample app's
 * console (`/forge/p/shop`), query kept, whose pages are all mounted, each in
 * the app's own shell (the frame and its nav column, with the demo's nav); and
 * a compact card offers the optional forge tour, which never starts by itself.
 * The app's Agents pages (demoAgentsRoutes.tsx) open at their own paths, and
 * the visitor is the shop's Alex Demo, signed in with no credential.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { createMemoryHistory, createRouter, RouterProvider } from "@tanstack/react-router";

const tracked = vi.hoisted(() => [] as { event: string; props?: Record<string, unknown> }[]);
const telemetry = vi.hoisted(() => ({ initTelemetry: vi.fn(async () => false) }));
vi.mock("@/lib/telemetry", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/lib/telemetry")>()), initTelemetry: telemetry.initTelemetry }));
vi.mock("@/lib/analytics", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/analytics")>()),
  trackEvent: (event: string, props?: Record<string, unknown>) => tracked.push({ event, props }),
}));
// The root's other residents read stores and the network; they are not what this tests.
vi.mock("@/components/PageVisitTracker", () => ({ PageVisitTracker: () => null }));
vi.mock("@/components/Modals/ModalLayer", () => ({ ModalLayer: () => null }));
vi.mock("@/components/NewBuildPrompt", () => ({ NewBuildPrompt: () => null }));
vi.mock("@/lib/toast", () => ({ Toaster: () => null }));
vi.mock("@/components/Onboarding/JourneyTour", () => ({ JourneyTour: () => <div data-testid="journey-tour" /> }));
vi.mock("@/components/Forge/Demo/DemoConsole", () => ({ DemoConsole: () => <main data-testid="demo-console" /> }));
// The shell's frame and keyboard host are the app's, real; the demo's nav body
// (its own test: Forge/Demo/__tests__/DemoNav.test.tsx) reads the catalog and the console model.
vi.mock("@/components/Forge/Demo/DemoNav", async () => {
  const { useSession } = await import("@/lib/session");
  return { DemoNav: ({ pathname }: { pathname: string }) => {
    const session = useSession();
    return <nav data-testid="demo-nav" data-pathname={pathname} data-signed-in={session.signedIn} data-user={session.user?.id ?? "anonymous"} />;
  } };
});
// The console's pages, one test id each; the layouts pass through.
vi.mock("@/forgeConsolePages", async () => {
  const { Outlet } = await import("@tanstack/react-router");
  const { useObsReadOnly } = await import("@/components/Forge/Observability/obsReadOnly");
  const page = (name: string) => () => {
    const { readOnly, reason } = useObsReadOnly();
    return <main data-testid={`console-${name}`} data-read-only={readOnly} data-read-only-reason={reason} />;
  };
  const names = ["overview", "workload", "releases", "release", "observabilityView", "dashboards", "dashboard", "environments", "environment", "secrets", "domains", "activity", "data", "storage", "siteInsights", "orgObservability", "landing", "legacyEnv", "legacyDomains", "legacyCommand"];
  return { forgeConsolePages: { layout: Outlet, console: Outlet, orgLayout: Outlet, ...Object.fromEntries(names.map((n) => [n, page(n)])) }, preloadForgeConsole: () => {} };
});
// The Agents pages (demoAgentsRoutes.tsx), one test id each: the chat app reads the route itself.
vi.mock("@/App", async () => {
  const { useRouterState } = await import("@tanstack/react-router");
  return { default: function DemoAgentsApp() { return <main data-testid="agents-app" data-pathname={useRouterState({ select: (s) => s.location.pathname })} />; } };
});
vi.mock("@/components/inbox/InboxPage", () => ({ InboxPage: () => <main data-testid="agents-inbox" /> }));
vi.mock("@/components/Connectors/ConnectorsPage", () => ({ ConnectorsPage: () => <main data-testid="agents-connectors" /> }));
vi.mock("@/components/Settings/cloud/machines", async () => {
  const { useParams } = await import("@tanstack/react-router");
  return { MachinesSection: () => <main data-testid="agents-sandboxes" data-machine={(useParams({ strict: false }) as { machineId?: string }).machineId ?? ""} /> };
});
vi.mock("@/components/workflows/WorkflowsShell", async () => ({ WorkflowsLayout: (await import("@tanstack/react-router")).Outlet }));
vi.mock("@/components/workflows/list/WorkflowsListPage", () => ({ WorkflowsListPage: () => <main data-testid="agents-workflows" /> }));
vi.mock("@/components/workflows/detail/WorkflowDetailPage", () => ({ WorkflowDetailPage: () => <main data-testid="agents-workflow" /> }));
vi.mock("@/components/runs/RunsPage", () => ({ RunsPage: () => <main data-testid="agents-runs" /> }));
vi.mock("@/components/runs/RunDetailPage", () => ({ RunDetailPage: () => <main data-testid="agents-run" /> }));
vi.mock("@/components/workflows/AutomationRedirectPage", () => ({ AutomationRedirectPage: () => <main data-testid="agents-automation" /> }));
vi.mock("@/demoBundle/DemoConsoleProviders", () => ({ DemoConsoleProviders: ({ children }: { children: React.ReactNode }) => children }));
// The boot installs the demo transport through a lazy import() whose fixture
// chain (sample metrics, traces, scenarios) is still loading when the file's
// tests are done, and vitest then fails the run with EnvironmentTeardownError
// ("Cannot load …metricsTypes.ts … after the environment was torn down"),
// intermittently. DemoConsole is mocked above, so nothing here reads that data:
// the transport is mocked too, and nothing loads after teardown.
vi.mock("@/components/Forge/Demo/demoTransport", () => ({ createDemoTransport: () => ({}) }));

import { getTourShell, getTourStorage } from "@/components/Onboarding/tourShell";
import { resetDemoSessionForTests } from "@/components/Forge/Demo/demoSession";
import { resetShellForTests } from "@/lib/shell";
import { buildDemoShellTree, DEMO_SESSION } from "@/demoShellRoutes";
import { APP_USER } from "@/fixtures/shop/user";

// This file asserts module-evaluation boot calls, before the first test.
// Vitest 5 clears mock history before each test by default.
vi.setConfig({ clearMocks: false });

function renderDemoShell(path: string) {
  const router = createRouter({ routeTree: buildDemoShellTree(), history: createMemoryHistory({ initialEntries: [path] }) });
  render(<RouterProvider router={router} />);
  return router;
}

const searchOf = (router: ReturnType<typeof renderDemoShell>) => router.state.location.search as Record<string, unknown>;

beforeEach(() => {
  // The shell's resizable nav column measures the panels beside it.
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  resetShellForTests("demo");
  resetDemoSessionForTests();
  tracked.length = 0;
  window.localStorage.clear();
});

afterEach(() => {
  cleanup();
  resetShellForTests();
});

describe("the demo shell's boot", () => {
  it("runs the tour as the forge shell, keeps progress in memory only, and starts telemetry", async () => {
    // Evaluating the route module is the boot.
    expect(getTourShell()).toBe("forge");
    expect(telemetry.initTelemetry).toHaveBeenCalled();
    const storage = getTourStorage();
    expect(storage.kind).toBe("local");
    await storage.set("onboarding.tour.forge.v2.completed", "completed");
    expect(await storage.get("onboarding.tour.forge.v2.completed")).toBe("completed");
    // Nothing reached the browser's storage: the next visit starts fresh.
    expect(window.localStorage.length).toBe(0);
  });
});

describe("the demo shell's routes", () => {
  it("leads bare entry with the Home, without starting a tour", async () => {
    const router = renderDemoShell("/?rid=abcdefgh1234&utm_source=landing");
    await screen.findByTestId("demo-console");
    expect(router.state.location.pathname).toBe("/forge/demo");
    expect(searchOf(router)).toMatchObject({section:"home", rid:"abcdefgh1234", utm_source:"landing"});
    expect(searchOf(router).tour).toBeUndefined();
    expect(screen.queryByTestId("tour-callout")).toBeNull();
  });
  it.each(["/auth", "/oauth/cli?port=1", "/claim", "/apps", "/forge/p/shop/env/prod", "/settings", "/settings/billing"])(
    "sends %s to the sample app's console overview",
    async (path) => {
      const router = renderDemoShell(path);
      expect(await screen.findByTestId("console-overview")).toBeInTheDocument();
      expect(router.state.location.pathname).toBe("/forge/p/shop");
      expect(screen.getByTestId("journey-tour")).toBeInTheDocument();
      expect(document.querySelector("[data-shell='demo']")).not.toBeNull();
    },
  );

  it.each([
    ["/forge/p/shop/releases", "console-releases"],
    ["/forge/p/shop/environments", "console-environments"],
    ["/forge/p/shop/environments/prod", "console-environment"],
    ["/forge/p/shop/secrets", "console-secrets"],
    ["/forge/p/shop/domains", "console-domains"],
    ["/forge/p/shop/activity", "console-activity"],
    ["/forge/p/shop/data", "console-data"],
    ["/forge/p/shop/storage", "console-storage"],
    ["/forge/p/shop/observability/traces", "console-observabilityView"],
    ["/forge/p/shop/observability/dashboards", "console-dashboards"],
    ["/forge/p/shop/site-insights", "console-siteInsights"],
    ["/forge/p/shop/site-insights/seo", "console-siteInsights"],
  ])("mounts the console page at %s", async (path, testId) => {
    const router = renderDemoShell(path);
    const page = await screen.findByTestId(testId);
    expect(page).toHaveAttribute("data-read-only", "true");
    expect(page).toHaveAttribute("data-read-only-reason", "Read-only demo");
    expect(router.state.location.pathname).toBe(path);
  });

  it("sends the old Speed insights URL to Site insights, keeping its search", async () => {
    const router = renderDemoShell("/forge/p/shop/speed-insights?device=mobile");
    expect(await screen.findByTestId("console-siteInsights")).toBeInTheDocument();
    await waitFor(() => expect(router.state.location.pathname).toBe("/forge/p/shop/site-insights"));
    expect(router.state.location.search).toMatchObject({ device: "mobile" });
  });

  it.each([
    ["/forge/p/shop", "console-overview"],
    ["/forge/p/shop/observability/traces", "console-observabilityView"],
    ["/forge/demo?section=home", "demo-console"],
  ])("draws %s in the public-preview shell, for the shop's visitor with no credential", async (path, testId) => {
    renderDemoShell(path);
    const page = await screen.findByTestId(testId);
    // Public-preview presentation only: the page in its one main region, the nav beside it.
    expect(await screen.findByTestId("shell-nav")).toBeInTheDocument();
    expect(screen.getByTestId("shell-main")).toContainElement(page);
    expect(document.querySelector("[data-shell-frame]")).not.toBeNull();
    expect(await screen.findByTestId("demo-nav")).toHaveAttribute("data-pathname", path.split("?")[0]);
    expect(screen.getByTestId("demo-nav")).toHaveAttribute("data-signed-in", "true");
    expect(screen.getByTestId("demo-nav")).toHaveAttribute("data-user", APP_USER.id);
    // No Setup Guide: the demo has nothing to set up.
    expect(screen.queryByTestId("setup-guide")).toBeNull();
  });

  it("draws the not-found page outside the shell: it is not a page of the console", async () => {
    renderDemoShell("/forge/p/shop/nope");
    expect(await screen.findByTestId("demo-not-found")).toBeInTheDocument();
    expect(screen.queryByTestId("shell-nav")).toBeNull();
  });

  it("says a shop URL with no page is not found, instead of silently showing the Overview", async () => {
    const router = renderDemoShell("/forge/p/shop/nope")
    expect(await screen.findByTestId("demo-not-found")).toHaveTextContent("No page here")
    expect(router.state.location.pathname).toBe("/forge/p/shop/nope")
    fireEvent.click(screen.getByRole("link", { name: "Go to the Overview" }))
    await waitFor(() => expect(router.state.location.pathname).toBe("/forge/p/shop"))
  });

  it.each(["/forge/p/shop/usage", "/forge/p/other/usage"])("sends %s, a page the demo does not serve, to the Overview", async (path) => {
    const router = renderDemoShell(`${path}?env=prod`)
    expect(await screen.findByTestId("console-overview")).toBeInTheDocument()
    expect(router.state.location.pathname).toBe("/forge/p/shop")
    expect(searchOf(router)).toMatchObject({ env: "prod" })
  });

  it("opens another project's link on shop, the demo's one project, at the same page", async () => {
    const router = renderDemoShell("/forge/p/other/releases?env=prod")
    expect(await screen.findByTestId("console-releases")).toBeInTheDocument()
    expect(router.state.location.pathname).toBe("/forge/p/shop/releases")
    expect(searchOf(router)).toMatchObject({ env: "prod" })
  });

  it("keeps /forge/demo (the tour's console) and sends /demo there", async () => {
    const router = renderDemoShell("/demo?view=traces");
    expect(await screen.findByTestId("demo-console")).toBeInTheDocument();
    expect(router.state.location.pathname).toBe("/forge/demo");
  });

  it("opens a legacy logs tour URL on the console's Logs, without sending it to auth or a prerequisite", async () => {
    const router = renderDemoShell("/forge/demo?shell=demo&view=logs&tour=forge:fg-logs");
    await screen.findByTestId("console-observabilityView");
    expect(router.state.location.pathname).toBe("/forge/p/shop/observability/logs");
    expect(searchOf(router)).toMatchObject({ shell: "demo", tour: "forge:fg-logs" });
    expect(screen.queryByTestId("demo-tip")).toBeNull();
  });

  it("keeps the query across the redirect (a landing link's rid and utm_*)", async () => {
    const router = renderDemoShell("/?rid=abcdefgh1234&utm_source=landing&tour=forge:fg-trace");
    await screen.findByTestId("console-overview");
    expect(router.state.location.pathname).toBe("/forge/p/shop");
    expect(router.state.location.searchStr).toContain("rid=abcdefgh1234");
    expect(router.state.location.searchStr).toContain("utm_source=landing");
  });
});

describe("the demo's Agents pages", () => {
  it.each([
    ["/project/shop-proj-shop", "agents-app"],
    ["/c/shop-chat-cart-totals", "agents-app"],
    ["/c/shop-chat-cart-totals/t/thread-1", "agents-app"],
    ["/new", "agents-app"],
    ["/inbox", "agents-inbox"],
    ["/connectors", "agents-connectors"],
    ["/workflows/library", "agents-workflows"],
    ["/workflows/runs", "agents-runs"],
    ["/settings/machines", "agents-sandboxes"],
  ])("opens %s at its own path, in the shell, without a bounce", async (path, testId) => {
    const router = renderDemoShell(path);
    const page = await screen.findByTestId(testId);
    expect(router.state.location.pathname).toBe(path);
    expect(screen.getByTestId("shell-main")).toContainElement(page);
  });

  it("opens one sandbox at its own path, and sends the /machines alias to the list", async () => {
    renderDemoShell("/settings/machines/shop-d-cloud");
    expect(await screen.findByTestId("agents-sandboxes")).toHaveAttribute("data-machine", "shop-d-cloud");
    cleanup();
    const alias = renderDemoShell("/machines?from=chat");
    await screen.findByTestId("agents-sandboxes");
    expect(alias.state.location.pathname).toBe("/settings/machines");
    expect(alias.state.location.search).toMatchObject({ from: "chat" });
  });

  it("signs the visitor in as the shop's Alex Demo, with no token", async () => {
    expect(DEMO_SESSION).toMatchObject({ isAuthenticated: true, isLoading: false, user: { id: APP_USER.id, name: "Alex Demo" } });
    expect(await DEMO_SESSION.getToken()).toBeNull();
  });
});

describe("every demo page entry starts its own concise tour", () => {
  it("opens the current-page callout automatically without a tour query or Take-tour click", async () => {
    const router = renderDemoShell("/forge/p/shop");
    await screen.findByTestId("console-overview");
    await waitFor(() => expect(screen.getByTestId("tour-callout")).toBeInTheDocument());
    expect(searchOf(router).tour).toBeUndefined();
    expect(screen.queryByTestId("demo-page-tour-start")).toBeNull();
    expect(screen.queryByTestId("demo-tour-toast")).toBeNull();
  });

  it("dismisses for this visit without navigating the site", async () => {
    const router = renderDemoShell("/forge/p/shop");
    await screen.findByTestId("console-overview");
    await waitFor(() => fireEvent.click(screen.getByTestId("tour-next")));
    await waitFor(() => expect(screen.queryByTestId("tour-callout")).toBeNull());
    expect(router.state.location.pathname).toBe("/forge/p/shop");
    expect(screen.getByTestId("demo-page-info")).toBeInTheDocument();
  });

  it("hides the toast over a deep link to a step, and opens the step's console page", async () => {
    const router = renderDemoShell("/forge/demo?view=traces&tour=forge:fg-trace");
    await screen.findByTestId("console-observabilityView");
    expect(router.state.location.pathname).toBe("/forge/p/shop/observability/traces");
    expect(screen.queryByTestId("demo-tour-toast")).toBeNull();
    expect(searchOf(router).tour).toBe("forge:fg-trace");
  });
});
