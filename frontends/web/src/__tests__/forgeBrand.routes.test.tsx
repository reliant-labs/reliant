// Copyright (c) 2025 Reliant Labs

/**
 * The forge host mounts the app's one route tree (routes.tsx, U6) as the
 * forge BRAND. What the brand changes is decided when the module evaluates,
 * so each brand gets a fresh import of it:
 *
 *   - the boot points the tour at the forge shell, with progress in this
 *     origin's localStorage, and takes the landing handoff for the first
 *     page_visited event;
 *   - the root carries `data-shell="forge"` and mounts JourneyTour (and the
 *     landing journey) in place of Reliant's OnboardingWizard, so the tour
 *     runs on the public demo, signed out;
 *   - `/forge/demo` and `/demo` leave for the demo bundle on both brands,
 *     signed out too; every app page is still behind the sign-in guard.
 */

import { afterAll, beforeAll, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import { createMemoryHistory, createRouter, isRedirect, RouterProvider, type AnyRoute } from "@tanstack/react-router";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ComponentType } from "react";

const firstVisitProps = vi.hoisted(() => ({ seen: [] as unknown[] }));

// The root's other residents read stores and the network; they are not what this tests.
vi.mock("@/components/Orgs/ActiveOrgBinding", () => ({ ActiveOrgBinding: () => null }));
vi.mock("@/components/PageVisitTracker", () => ({
  PageVisitTracker: (props: { firstVisitProps?: unknown }) => {
    firstVisitProps.seen.push(props.firstVisitProps);
    return null;
  },
}));
vi.mock("@/components/Shortcuts/ShortcutHost", () => ({ ShortcutHost: ({ children }: { children: unknown }) => children }));
vi.mock("@/components/Modals/ModalLayer", () => ({ ModalLayer: () => null }));
vi.mock("@/components/Projects/AddProjectDialog", () => ({ AddProjectDialogHost: () => null }));
vi.mock("@/components/Automations/dialog/AutomationDialogHost", () => ({ AutomationDialogHost: () => null }));
vi.mock("@/components/AnonSignInNudge", () => ({ AnonSignInNudge: () => null }));
vi.mock("@/lib/toast", async (importOriginal) => ({ ...(await importOriginal<typeof import("@/lib/toast")>()), Toaster: () => null }));
vi.mock("@/components/NewBuildPrompt", () => ({ NewBuildPrompt: () => null }));
vi.mock("@/components/ClientMinimumWatch", () => ({ ClientMinimumWatch: () => null }));
vi.mock("@/components/Settings/GlobalUpdateHandler", () => ({ GlobalUpdateHandler: () => null }));
vi.mock("@/components/Onboarding", () => ({
  ContextualTipsLayer: () => null,
  OnboardingWizard: () => <div data-testid="onboarding-wizard" />,
}));
vi.mock("@/components/Layout/GitHubSyncBanner", () => ({ GitHubSyncStatus: () => null }));
vi.mock("@/components/Forge/QueuedDeployWatch", () => ({ QueuedDeployWatch: () => null }));
vi.mock("@/components/Onboarding/JourneyTour", () => ({ JourneyTour: () => <div data-testid="journey-tour" /> }));
vi.mock("@/components/ForgeShell/ForgeLandingJourney", () => ({ ForgeLandingJourney: () => <div data-testid="landing-journey" /> }));
vi.mock("@/components/AuthScreen", () => ({ AuthScreen: () => <div data-testid="auth-screen" /> }));
vi.mock("@/hooks/useAuthMode", () => ({ useAuthMode: () => ({ authMode: "supabase", loading: false }) }));
// The ML tab's page (forgeConsolePages.orgMl): every ML request it makes, the
// entitlement read first, is made from inside it, so a visit that never
// mounts it sends none.
const mlRouteMounts = vi.hoisted(() => ({ count: 0 }));
vi.mock("@/components/Forge/Ml/MlRoute", () => ({
  MlRoute: () => {
    mlRouteMounts.count += 1;
    return <div data-testid="ml-route" />;
  },
}));

import { FORGE_TOUR_STORAGE_KEY } from "@/components/ForgeShell/forgeTourBoot";

/**
 * routes.tsx, evaluated afresh as `brand`'s page load would, with the module
 * instances it shares: a fresh registry, so the shell, the tour and the auth
 * store read here are the ones the tree was built against.
 */
async function loadTree(brand: "forge" | "reliant") {
  vi.resetModules();
  const shell = await import("@/lib/shell");
  shell.resetShellForTests(brand);
  const tour = await import("@/components/Onboarding/tourShell");
  const { useAuthStore } = await import("@/store/authStore");
  const { routeTree } = await import("@/routes");
  const signOut = () => useAuthStore.setState({ user: null, session: null, initialized: true, loading: false });
  const signIn = () => useAuthStore.setState({ user: { id: "u-1" } as never, initialized: true, loading: false });
  return { routeTree: routeTree as AnyRoute, tour, shell, signOut, signIn };
}

type Loaded = Awaited<ReturnType<typeof loadTree>>;

function renderAt(routeTree: AnyRoute, path: string) {
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  );
  return router;
}

type CodeSplit = { preload: () => Promise<unknown> };

/** The code-split components a visit to `path` renders. */
function codeOf(routeTree: AnyRoute, path: string): CodeSplit[] {
  const router = createRouter({ routeTree });
  return router
    .matchRoutes(path, {})
    .map((m) => (router.routesById as Record<string, AnyRoute>)[m.routeId].options.component as Partial<CodeSplit> | undefined)
    .filter((c): c is CodeSplit => !!c?.preload);
}

/** Loads `path`'s code, so a wait after it times the guard and not the import of the page's modules. */
const loadCodeOf = (routeTree: AnyRoute, path: string) => Promise.all(codeOf(routeTree, path).map((c) => c.preload()));

/** Where the tree's route at `path` sends a visit with `searchStr`: the href of the redirect its beforeLoad throws. */
/** Where `path` sends a visitor (its beforeLoad's redirect): an href off the app, or a path in it. */
async function handoffOf(routeTree: AnyRoute, path: string, searchStr: string): Promise<string | undefined> {
  const route = createRouter({ routeTree }).routesByPath[path as never] as AnyRoute;
  const search = Object.fromEntries(new URLSearchParams(searchStr));
  try {
    await (route.options.beforeLoad as (ctx: unknown) => unknown)({ location: { searchStr, search } });
  } catch (err) {
    if (isRedirect(err)) return err.options.href ?? err.options.to;
    throw err;
  }
  return undefined;
}

afterAll(() => {
  window.localStorage.clear();
});

describe("the forge brand", () => {
  let app: Loaded;
  let tree: AnyRoute;
  const signOut = () => app.signOut();
  const signIn = () => app.signIn();
  beforeAll(async () => {
    window.history.replaceState(null, "", "/?journey=forge&utm_campaign=c-1");
    app = await loadTree("forge");
    tree = app.routeTree;
    window.history.replaceState(null, "", "/");
    // /apps and /sites redirect to /projects, whose page the router loads
    // before the guard can run. Its first import takes seconds on a busy
    // machine: load it here, so the guard tests time the guard.
    const router = createRouter({ routeTree: tree });
    await router.loadRouteChunk(router.routesByPath["/projects" as never] as never);
  }, 60_000);
  afterAll(() => {
    app.shell.resetShellForTests();
    app.tour.setTourShell(null);
    app.tour.setTourStorage(app.tour.settingsTourStorage);
  });

  it("boots the tour as the forge shell's, with progress in this origin's localStorage", async () => {
    expect(app.tour.getTourShell()).toBe("forge");
    const storage = app.tour.getTourStorage();
    expect(storage.kind).toBe("local");
    await storage.set("onboarding.tour.forge.v2.completed", "completed");
    expect(JSON.parse(window.localStorage.getItem(FORGE_TOUR_STORAGE_KEY) ?? "{}")).toEqual({
      "onboarding.tour.forge.v2.completed": "completed",
    });
    // The override, not the hostname, decides: jsdom is on localhost.
    expect(window.location.hostname).not.toMatch(/forge/);
  });

  it("mounts the tour and the landing journey at the root, signed out", async () => {
    signOut();
    firstVisitProps.seen.length = 0;
    renderAt(tree, "/auth");
    expect(await screen.findByTestId("auth-screen", {}, { timeout: 15_000 })).toBeInTheDocument();
    expect(screen.getByTestId("journey-tour")).toBeInTheDocument();
    expect(screen.getByTestId("landing-journey")).toBeInTheDocument();
    // Reliant's checklist and wizard are not the forge brand's.
    expect(screen.queryByTestId("onboarding-wizard")).not.toBeInTheDocument();
    expect(document.querySelector("[data-shell='forge']")).not.toBeNull();
    // The landing handoff, taken before the router existed.
    expect(firstVisitProps.seen.at(-1)).toEqual({ utm_campaign: "c-1", journey: "forge" });
    cleanup();
  });

  it("sends /forge/demo and /demo to the demo bundle, keeping the query, signed out", async () => {
    signOut();
    expect(await handoffOf(tree, "/forge/demo", "?tour=forge:fg-console")).toBe("https://demo.reliantlabs.io/forge/demo?tour=forge:fg-console");
    expect(await handoffOf(tree, "/demo", "?tour=forge&view=traces")).toBe("https://demo.reliantlabs.io/forge/demo?tour=forge&view=traces");
  });

  it("opens the page they name on the forge tour's sample app, in the shell, signed in", async () => {
    signIn();
    expect(await handoffOf(tree, "/forge/demo", "?view=traces")).toBe("/forge/p/sample_shop/observability/traces");
    expect(await handoffOf(tree, "/demo", "")).toBe("/forge/p/sample_shop");
  });

  // While a guarded page's code is on its way the visitor sees nothing of it, and then is sent to sign in.
  it("shows a signed-out visitor none of a guarded page while its code loads", async () => {
    signOut();
    const path = "/forge/p/shop/environments";
    let arrive!: () => void;
    const held = new Promise<void>((resolve) => (arrive = resolve));
    const code = codeOf(tree, path);
    expect(code.length).toBeGreaterThan(0);
    const spies = code.map((c) => {
      const load = c.preload.bind(c);
      return vi.spyOn(c, "preload").mockImplementation(() => held.then(load));
    });
    try {
      const router = renderAt(tree, path);
      await waitFor(() => expect(spies.some((s) => s.mock.calls.length > 0)).toBe(true));
      expect(document.body.textContent).toBe("");
      arrive();
      await Promise.all(code.map((c) => c.preload()));
      await waitFor(() => expect(router.state.location.pathname).toBe("/auth"), { timeout: 15_000 });
    } finally {
      spies.forEach((s) => s.mockRestore());
      cleanup();
    }
  }, 120_000);

  it.each(["/apps", "/sites", "/forge/p/shop/environments"])("keeps %s behind the sign-in guard", async (path) => {
    await loadCodeOf(tree, path);
    signOut();
    const router = renderAt(tree, path);
    await waitFor(() => expect(router.state.location.pathname).toBe("/auth"), { timeout: 15_000 });
    cleanup();
  }, 120_000);

  // The ML tab is an org page: mounted under the sign-in layout (`_authenticated`,
  // routes.tsx AuthenticatedLayout) in both forms, and under `/o/$org`'s
  // membership resolution in the org form. A signed-out visitor is sent to sign
  // in before its page mounts, so no ML request leaves.
  it.each([
    ["/forge/ml/$view", ["/_authenticated"]],
    ["/forge/ml/$view/$", ["/_authenticated"]],
    ["/o/$org/ml/$view", ["/o/$org", "/o/$org/_authenticated"]],
    ["/o/$org/ml/$view/$", ["/o/$org", "/o/$org/_authenticated"]],
  ])("mounts %s under the sign-in guard", async (path, guards) => {
    const route = createRouter({ routeTree: tree }).routesByPath[path as never] as AnyRoute;
    const ancestors: string[] = [];
    for (let r: AnyRoute | undefined = route.parentRoute; r; r = r.parentRoute) ancestors.push(r.id);
    expect(ancestors).toEqual(expect.arrayContaining(guards));
    // The page the route renders is the one this file stands in for, so the
    // mount count below is the ML tab's.
    const Page = route.options.component as ComponentType & { preload?: () => Promise<void> };
    await Page.preload?.();
    const before = mlRouteMounts.count;
    render(<Page />);
    expect(await screen.findByTestId("ml-route")).toBeInTheDocument();
    expect(mlRouteMounts.count).toBe(before + 1);
    cleanup();
  });

  it.each(["/forge/ml/fleet", "/forge/ml/fleet/nodes/n-1", "/o/acme/ml/fleet", "/o/acme/ml/setup"])(
    "sends a signed-out visit to %s to sign in, without mounting the ML page",
    async (path) => {
      await loadCodeOf(tree, path);
      signOut();
      mlRouteMounts.count = 0;
      const router = renderAt(tree, path);
      await waitFor(() => expect(router.state.location.pathname).toBe("/auth"), { timeout: 15_000 });
      expect(screen.queryByTestId("ml-route")).not.toBeInTheDocument();
      expect(mlRouteMounts.count).toBe(0);
      cleanup();
    },
    120_000,
  );
});

describe("the Reliant brand", () => {
  let app: Loaded;
  beforeAll(async () => {
    app = await loadTree("reliant");
  }, 60_000);
  afterAll(() => app.shell.resetShellForTests());

  it("boots nothing of the forge brand's, and mounts the OnboardingWizard", async () => {
    const tree = app.routeTree;
    expect(app.tour.getTourShell()).toBe("reliant");
    expect(app.tour.getTourStorage().kind).toBe("settings");
    app.signOut();
    firstVisitProps.seen.length = 0;
    renderAt(tree, "/auth");
    expect(await screen.findByTestId("auth-screen", {}, { timeout: 15_000 })).toBeInTheDocument();
    expect(screen.getByTestId("onboarding-wizard")).toBeInTheDocument();
    expect(screen.queryByTestId("landing-journey")).not.toBeInTheDocument();
    expect(document.querySelector("[data-shell]")).toBeNull();
    expect(firstVisitProps.seen.at(-1)).toBeUndefined();
    cleanup();
  });
});
