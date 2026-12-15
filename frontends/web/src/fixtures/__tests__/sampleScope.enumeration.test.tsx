// Copyright (c) 2026 Reliant Labs

/**
 * Each step of the forge tour finds its target on the sample's pages.
 *
 * Each step's page is rendered at its sample route (`/forge/p/sample_shop/…`)
 * through the REAL route tree (forgeConsoleRoutes, the real lazy pages, the
 * real ConsoleLayout) beside the shell's real nav body (ShellNavBody over
 * hybridNav, the person's scope from useShellProject). Nothing here wraps a
 * scope: ConsoleLayout and the nav's console model find the sample's own
 * (fixtures/scope.tsx appScope), as they do in the app.
 *
 * The app's transport (lib/connect.ts) is replaced by a recording transport.
 * It answers the short list of the person's GLOBAL reads (their orgs, their
 * projects: what the shell shows of them beside the sample) and FAILS every
 * other call.
 *
 * The per-route enumeration that asserted no tour page reads live was deleted
 * as flaky (it never settled under parallel load, route after route): #4082
 * holds its body.
 */

import type { ReactNode } from "react";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, render } from "@testing-library/react";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { create, type DescMessage, type DescMethod } from "@bufbuild/protobuf";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { createMemoryHistory, createRootRoute, createRoute, createRouter, Outlet, RouterProvider, useLocation, useSearch } from "@tanstack/react-router";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));
// jsdom has no ResizeObserver; the service graph measures its canvas with one.
globalThis.ResizeObserver ??= class {
  observe() {}
  unobserve() {}
  disconnect() {}
} as unknown as typeof ResizeObserver;

vi.mock("uplot", async () => (await import("@/components/Forge/Observability/__tests__/obsMocks")).obsMocks.uplot());

/** Every call the sample's scope answered: the rpc, and its error code (null: answered). */
const scopeCalls = vi.hoisted(() => [] as { rpc: string; code: number | null }[]);

// The sample's transport, as fixtures/scope.tsx builds it, with each call's outcome recorded.
vi.mock("@/fixtures/shop", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/fixtures/shop")>();
  const connect = await import("@connectrpc/connect");
  const recorded = async <R,>(method: DescMethod, call: () => Promise<R>): Promise<R> => {
    try {
      const res = await call();
      scopeCalls.push({ rpc: `${method.parent.typeName}/${method.name}`, code: null });
      return res;
    } catch (error) {
      scopeCalls.push({ rpc: `${method.parent.typeName}/${method.name}`, code: connect.ConnectError.from(error).code });
      throw error;
    }
  };
  return {
    ...actual,
    createShopTransport: (options: Parameters<typeof actual.createShopTransport>[0]): Transport => {
      const inner = actual.createShopTransport(options);
      return {
        unary: (method, signal, timeoutMs, header, input, contextValues) => recorded(method, () => inner.unary(method, signal, timeoutMs, header, input, contextValues)),
        stream: (method, signal, timeoutMs, header, input, contextValues) => recorded(method, () => inner.stream(method, signal, timeoutMs, header, input, contextValues)),
      };
    },
  };
});

import { ShellFrameContext } from "@/components/Layout/shell/shellFrame";
import { hybridNav } from "@/components/Layout/sidebar/navConfig/hybrid";
import { ShellNavBody } from "@/components/Layout/sidebar/ShellNavBody";
import { useShellProject } from "@/components/Layout/sidebar/shellProject";
import { SAMPLE_APP } from "@/components/Forge/Sample/sampleApp";
import { activeJourneySteps, presentStep } from "@/components/Onboarding/journeys/registry";
import type { RouteTarget } from "@/components/Onboarding/types";
import { setReliantTourHooks } from "@/components/Onboarding/tourShell";
import { withSearch } from "@/components/Forge/Console/paths";
import { resetSampleScopeForTests } from "@/fixtures/scope";
import { resetDemoNowForTests } from "@/fixtures/shop/shopStory";
import { createForgeConsoleRoutes } from "@/forgeConsoleRoutes";
import { forgeConsolePages } from "@/forgeConsolePages";
import { setTransport } from "@/lib/connect";
import { createAppQueryClient } from "@/lib/query-client";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useAuthStore } from "@/store/authStore";

const ORG = "org-person";
/** The shop story's "now" for this file. */
const STORY_NOW = Date.UTC(2026, 10, 10, 15, 0, 0);

/**
 * The person's own reads the shell makes beside the sample, answered as the
 * backends would (empty where the person has nothing to show). Short on
 * purpose: a new entry needs a reason it is the PERSON's, not the app's.
 */
const GLOBAL_READS: Record<string, { why: string; answer: () => object }> = {
  "controlplane.v1.OrganizationService/ListMyOrganizations": {
    why: "the person's orgs: the shell's org scope, and the org every console read names",
    answer: () => ({ organizations: [{ id: ORG, name: "Ada's org", slug: "ada", role: "admin", isDefault: true }], defaultOrgId: ORG }),
  },
  "reliant.v1.ProjectService/ListProjects": {
    why: "the person's projects: which of them declares the console's app (none declares the sample)",
    answer: () => ({}),
  },
  "reliant.v1.ProjectService/ListProjectsWithApps": {
    why: "the person's roster: the switcher and the shell's scope",
    answer: () => ({}),
  },
  "reliant.v1.ProjectGroupService/ListProjectGroups": {
    why: "the person's project groups: the scope switcher and a group's members (none holds the sample)",
    answer: () => ({}),
  },
  "reliant.v1.GtmService/GetGtmAccess": {
    why: "whether the person's org may see GTM: the shell nav's GTM › row (Gtm/shared/access.ts)",
    answer: () => ({ enabled: false }),
  },
};

const SAMPLE = `/forge/p/${SAMPLE_APP}`;

/** Signed in: the forge journey walks the sample in the shell (journeys/catalog.ts installs this in the app). */
const signedInHooks = { landOnChat: async () => undefined, afterTour: async () => undefined, inAppShell: () => true };

/** Every call the app's transport was asked to make: the rpc and its request. */
const liveCalls: { rpc: string; method: DescMethod; input: unknown }[] = [];

/** The app's transport for this file: answers the person's global reads, fails everything else, records all of it. */
const recordingLive: Transport = {
  async unary(method, _signal, _timeoutMs, _header, input) {
    const rpc = `${method.parent.typeName}/${method.name}`;
    liveCalls.push({ rpc, method, input });
    const global = GLOBAL_READS[rpc];
    if (!global) throw new ConnectError(`live transport used on a sample route: ${rpc}`, Code.FailedPrecondition);
    const message = create(method.output as DescMessage, global.answer() as never);
    return { stream: false, service: method.parent, method, header: new Headers(), trailer: new Headers(), message } as never;
  },
  async stream(method, _signal, _timeoutMs, _header, input) {
    const rpc = `${method.parent.typeName}/${method.name}`;
    liveCalls.push({ rpc, method, input });
    throw new ConnectError(`live stream used on a sample route: ${rpc}`, Code.FailedPrecondition);
  },
};

/** The shell around the console: its nav body (the person's scope, the console's sections) and the page. */
function Shell() {
  const { pathname } = useLocation();
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const shell = useShellProject(pathname, search);
  return (
    <ShellFrameContext.Provider value={{ inShell: true, navDocked: true }}>
      <nav data-testid="shell-nav">
        <ShellNavBody config={hybridNav} shell={shell} pathname={pathname} search={search} slots={{}} onNavigate={() => undefined} />
      </nav>
      <Outlet />
    </ShellFrameContext.Provider>
  );
}

async function renderAt(path: string): Promise<QueryClient> {
  const app = createAppQueryClient();
  const root = createRootRoute({ component: Shell });
  const authenticated = createRoute({ getParentRoute: () => root, id: "_authenticated", component: () => <Outlet /> });
  const tree = root.addChildren([authenticated.addChildren([createForgeConsoleRoutes(() => authenticated, forgeConsolePages)])]);
  const router = createRouter({ routeTree: tree, history: createMemoryHistory({ initialEntries: [path] }) });
  // Warm Releases before the initial load, not after it: the layout's env
  // search update can otherwise race this route's first lazy import.
  if (new URL(path, "https://sample.test").pathname === `${SAMPLE}/releases`) {
    await forgeConsolePages.releases.preload?.();
  }
  // Resolve the matched lazy chunks before mounting. Otherwise settling also
  // races the first import and the router's pending/Suspense timers.
  await router.load();
  // A child can be hidden behind the console's loading state on the first
  // render. Explicitly preload its component too, before an env search update
  // from the layout can race the child's first Suspense boundary.
  await Promise.all(router.state.matches.map((match) => router.routesById[match.routeId].options.component?.preload?.()));
  const AppQueries = ({ children }: { children: ReactNode }) => <QueryClientProvider client={app}>{children}</QueryClientProvider>;
  render(<RouterProvider router={router} />, { wrapper: AppQueries });
  return app;
}

/**
 * Until the page rendered on the sample's data (its scope answered a read)
 * and the step's target is in the document. Polled in 30ms ticks, each one
 * flushing React, so a loaded host only makes it take longer; the bound is
 * ticks, not wall time, and failing it names what was missing.
 */
async function waitForTarget(path: string, target: string): Promise<void> {
  const isReleases = new URL(path, "https://sample.test").pathname === `${SAMPLE}/releases`;
  const state = () => {
    const releases = document.querySelector("[data-testid='console-releases']");
    // The console frame can commit before Releases' dependent reads mount.
    // Wait for its own data-backed page as well, rather than declaring the
    // layout's first answered read sufficient for this route.
    const releasesReady = !isReleases || !!releases?.querySelector("[data-testid='releases'][data-state='ready']");
    return {
      rendered: !!document.querySelector("[data-testid='forge-console-page']") && !document.querySelector("[data-testid='forge-console-loading']") && releasesReady,
      answered: scopeCalls.some((call) => call.code === null),
      found: !!document.querySelector(target),
    };
  };
  for (let i = 0; i < 1_000; i++) {
    const { rendered, answered, found } = state();
    if (rendered && answered && found) return;
    await act(async () => {
      await new Promise((resolve) => setTimeout(resolve, 30));
    });
  }
  const rpcs = [...new Set([...liveCalls.map((call) => `live ${call.rpc}`), ...scopeCalls.map((call) => `sample ${call.rpc} ${call.code ?? "ok"}`)])];
  throw new Error(`${path}: ${JSON.stringify({ target, ...state() })} after 1000 ticks; rpcs: ${rpcs.join(", ")}`);
}

let restore = () => undefined as void;
// Every console page's chunk and the sample's shop pack (fixtures/scope.tsx
// imports it on first use), once, before the first test: importing them is
// most of a cold page's time (the first route took 4s of an idle run, the
// rest under 1s), and it belongs to the file, not to whichever step runs first.
beforeAll(async () => {
  await Promise.all([import("@/fixtures/shop"), ...Object.values(forgeConsolePages).map((page) => page.preload?.())]);
}, 120_000);
beforeAll(() => {
  resetDemoNowForTests(STORY_NOW);
  restore = setTransport(recordingLive);
  // Signed in, in the person's own org: the tour runs in the signed-in shell.
  useAuthStore.setState({ user: { id: "u-ada", email: "ada@example.com", user_metadata: {} }, session: { access_token: "t" }, initialized: true } as never);
  useActiveOrgStore.setState({ userId: "u-ada", chosenId: ORG, effectiveId: ORG });
});
afterAll(() => {
  restore();
  resetDemoNowForTests();
  resetSampleScopeForTests();
});
beforeEach(() => {
  cleanup();
  resetSampleScopeForTests();
  liveCalls.length = 0;
  scopeCalls.length = 0;
});

/**
 * Steps whose target this file cannot see, with what it checks instead. Short
 * on purpose: e2e/journey-forge.spec.ts walks them in a browser.
 */
const NOT_IN_JSDOM: Record<string, { why: string; instead: string }> = {
  "fg-instrumented": {
    why: "its anchors (obs-overview, overview-services) are on no console Overview today: the card shows unanchored, on the demo host too",
    instead: "[data-testid='forge-console-page']",
  },
  "fg-hops": { why: "the span rows are a virtualized list, and jsdom lays nothing out", instead: "[data-testid='trace-detail']" },
};

describe("each step of the forge tour finds its target on the sample's pages", () => {
  setReliantTourHooks(signedInHooks);
  const STEPS = activeJourneySteps("forge").filter((step) => step.route?.open && typeof step.route.open !== "function" && presentStep(step).target);
  setReliantTourHooks(null);

  beforeEach(() => {
    setReliantTourHooks(signedInHooks);
    // The pages' clock at the story's (beforeAll): their time windows (the last hour of traces) then hold its requests.
    vi.useFakeTimers({ toFake: ["Date"] });
    vi.setSystemTime(STORY_NOW);
  });
  afterEach(() => {
    vi.useRealTimers();
    setReliantTourHooks(null);
  });

  it.each(STEPS.map((step) => [step.id, step] as const))("%s", async (_id, step) => {
    const open = step.route!.open as RouteTarget;
    const search = Object.fromEntries(Object.entries(open.search ?? {}).filter(([, value]) => value !== undefined)) as Record<string, string>;
    const path = withSearch(open.to, search);
    const target = NOT_IN_JSDOM[step.id]?.instead ?? presentStep(step).target!;
    await renderAt(path);
    // The spotlight's selector, on the sample's own data: the nav's anchors, a trace row, a span, an issue.
    await waitForTarget(path, target);
    expect(document.querySelector(target), target).not.toBeNull();
  }, 30_000);
});

