/**
 * A tour that STARTS opens on its stop's page; a visitor who wanders off
 * mid-tour stays where they went (Onboarding/tourStart.ts).
 *
 * The bug this pins: `demo.reliantlabs.io/?tour=forge` opened stop 1 of the
 * demo tour on the home, behind "This stop of the tour is on another page.
 * Open the page": a click the visitor should never have owed. Here against
 * the demo layer's real tour, through the pure rule and through a router
 * whose root wires it the way routes.tsx does, so TanStack's own `cause`
 * ("enter" for the document's first route, "stay" for every navigation
 * after) is what tells a start from a mid-tour click.
 */
import { act, render, waitFor } from "@testing-library/react";
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  defaultParseSearch,
  Outlet,
  redirect,
  RouterProvider,
} from "@tanstack/react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import "@/components/Onboarding/journeys/catalog";
import { DEMO_TRACE_ID } from "@/components/Onboarding/journeys/forge";
import { retainTourParam } from "@/components/Onboarding/tourParam";
import { setTourShell } from "@/components/Onboarding/tourShell";
import { tourStartHref } from "@/components/Onboarding/tourStart";
import { useTourNavigation, type TourNavigation } from "@/components/Onboarding/useTourNavigation";
import { installDemoLayer } from "@/lib/demoLayer";
import * as orgRoutesFlag from "@/lib/orgRoutesFlag";
import { useActiveOrgStore } from "@/store/activeOrgStore";
import { useTourStore } from "@/store/tourStore";

import { installPublicDemoLayer } from "../install";
import { TOUR_CHAT_ID } from "../tour";
import { WELCOME_TOUR } from "../Welcome";

/** Stop 1's page (dm-intro): the chat the tour opens. */
const STOP_ONE = `/c/${TOUR_CHAT_ID}`;
const TRACES = "/forge/p/shop/observability/traces";

beforeEach(() => {
  setTourShell("reliant");
  installPublicDemoLayer();
});
afterEach(() => {
  installDemoLayer(null);
  setTourShell(null);
});

/** `href` as a path and a parsed search; null stays null. */
function split(href: string | null): { path: string; search: Record<string, unknown> } | null {
  if (href === null) return null;
  const q = href.indexOf("?");
  return q < 0 ? { path: href, search: {} } : { path: href.slice(0, q), search: defaultParseSearch(href.slice(q)) };
}

function start(cause: string, url: string) {
  const at = url.indexOf("?");
  const [pathname, query] = at < 0 ? [url, ""] : [url.slice(0, at), url.slice(at)];
  return split(tourStartHref(cause, pathname, defaultParseSearch(query)));
}

describe("tourStartHref: where a navigation carrying `?tour=` lands", () => {
  const TABLE: ReadonlyArray<readonly [name: string, cause: string, url: string, want: { path: string; search: Record<string, unknown> } | null]> = [
    // A start (the document opened on this URL), on another page than the stop's: go there.
    ["a journey link on the home opens stop 1's page", "enter", "/?tour=forge", { path: STOP_ONE, search: { tour: "forge" } }],
    ["the demo journey by name too", "enter", "/?tour=demo", { path: STOP_ONE, search: { tour: "demo" } }],
    ["and the other journey it replaces", "enter", "/?tour=workflows", { path: STOP_ONE, search: { tour: "workflows" } }],
    ["from any page, not only the home", "enter", "/inbox?tour=demo", { path: STOP_ONE, search: { tour: "demo" } }],
    [
      "an explicit stop opens that stop's page, with its scope",
      "enter",
      "/?tour=demo:dm-trace",
      { path: TRACES, search: { tour: "demo:dm-trace", env: "prod", trace: DEMO_TRACE_ID } },
    ],
    ["an old step's link opens the stop covering it", "enter", "/?tour=forge:fg-releases-missing", { path: STOP_ONE, search: { tour: "forge:fg-releases-missing" } }],
    ["a bare old step id too", "enter", "/?tour=fg-deployments", { path: "/forge/p/shop/releases", search: { tour: "fg-deployments", env: "prod" } }],
    [
      "the link's attribution rides along",
      "enter",
      "/?tour=forge&journey=forge&utm_campaign=forge_demo",
      { path: STOP_ONE, search: { tour: "forge", journey: "forge", utm_campaign: "forge_demo" } },
    ],
    // A start already on the stop's page: nothing to do.
    ["a start on stop 1's page stays", "enter", `${STOP_ONE}?tour=demo`, null],
    ["a start on an explicit stop's page stays", "enter", `${TRACES}?tour=demo:dm-trace&trace=${DEMO_TRACE_ID}`, null],
    ["in an org's form of the page too", "enter", `/o/acme${STOP_ONE}?tour=demo`, null],
    // Mid-tour: the visitor's own navigation keeps `?tour=` (retainTourParam). They stay where they went.
    ["mid-tour, a click home stays home", "stay", "/?tour=demo:dm-intro", null],
    ["mid-tour, a click home on a later stop stays home", "stay", "/?tour=demo:dm-trace", null],
    ["mid-tour, any other page too", "stay", "/inbox?tour=demo:dm-overview", null],
    ["a preload is never a start", "preload", "/?tour=demo", null],
    // Not a tour step at all.
    ["no tour", "enter", "/", null],
    ["the picker is not a step", "enter", "/?tour=pick", null],
    ["an unknown tour", "enter", "/?tour=nope", null],
  ];

  it.each(TABLE)("%s", (_name, cause, url, want) => {
    if (want === null) expect(start(cause, url)).toBeNull();
    else expect(start(cause, url)).toEqual(want);
  });

  it.each([false, true])("keeps an off-step link's org instead of the active org (org links: %s)", (enabled) => {
    const previous = useActiveOrgStore.getState();
    const flag = vi.spyOn(orgRoutesFlag, "orgLinksEnabled").mockReturnValue(enabled);
    useActiveOrgStore.setState({ effectiveId: "org-a", segments: { "org-a": "a" } });
    try {
      expect(start("enter", "/o/b/inbox?tour=demo:dm-trace")).toEqual({
        path: "/o/b/apps/shop/observability/traces",
        search: { tour: "demo:dm-trace", env: "prod", trace: DEMO_TRACE_ID },
      });
    } finally {
      flag.mockRestore();
      useActiveOrgStore.setState(previous);
    }
  });

  it("never sends a start on again from where it sent it", () => {
    for (const url of ["/?tour=forge", "/?tour=demo:dm-trace", "/?tour=demo:dm-built", "/inbox?tour=demo:dm-tests"]) {
      const first = start("enter", url)!;
      expect(first, url).not.toBeNull();
      expect(tourStartHref("enter", first.path, first.search), url).toBeNull();
    }
  });
});

describe("in a router wired like routes.tsx", () => {
  let nav: TourNavigation | null = null;

  function Probe() {
    nav = useTourNavigation();
    return null;
  }

  function mount(url: string) {
    const rootRoute = createRootRoute({
      component: () => (
        <>
          <Probe />
          <Outlet />
        </>
      ),
      beforeLoad: ({ location, cause }) => {
        const href = tourStartHref(cause, location.pathname, (location.search ?? {}) as Record<string, unknown>);
        if (href) throw redirect({ href, replace: true });
      },
      search: { middlewares: [retainTourParam as never] },
    });
    const home = createRoute({ getParentRoute: () => rootRoute, path: "/", component: () => null });
    const anyPage = createRoute({ getParentRoute: () => rootRoute, path: "$", component: () => null });
    const router = createRouter({
      routeTree: rootRoute.addChildren([home, anyPage]),
      history: createMemoryHistory({ initialEntries: [url] }),
    });
    render(<RouterProvider router={router} />);
    return router;
  }

  const at = (router: ReturnType<typeof mount>) => ({
    path: router.state.location.pathname,
    tour: (router.state.location.search as Record<string, unknown>).tour,
  });

  beforeEach(() => {
    nav = null;
    useTourStore.setState({ isInitialized: true });
  });

  it("a link that starts the tour on the home opens stop 1's page", async () => {
    const router = mount("/?tour=forge");
    await waitFor(() => expect(at(router)).toEqual({ path: STOP_ONE, tour: "forge" }));
    expect(nav?.currentStepId).toBe("dm-intro");
  });

  it("a link that starts the tour on its stop's page stays there", async () => {
    const router = mount(`${STOP_ONE}?tour=demo`);
    await waitFor(() => expect(nav?.currentStepId).toBe("dm-intro"));
    expect(at(router)).toEqual({ path: STOP_ONE, tour: "demo" });
    expect(router.history.length).toBe(1);
  });

  it("mid-tour, a click home keeps the tour and stays home", async () => {
    const router = mount(`${STOP_ONE}?tour=demo:dm-chat`);
    await waitFor(() => expect(nav?.currentStepId).toBe("dm-chat"));
    // The shell's home link: no `tour` named, so the root keeps it (retainTourParam).
    await act(() => router.navigate({ to: "/" }));
    await waitFor(() => expect(at(router)).toEqual({ path: "/", tour: "demo:dm-chat" }));
    // Settled: still home, the stop's page offered by its card, not forced.
    await act(() => router.invalidate());
    expect(at(router)).toEqual({ path: "/", tour: "demo:dm-chat" });
  });

  it("the welcome's Take the tour opens stop 1's page", async () => {
    const router = mount("/");
    await waitFor(() => expect(nav).not.toBeNull());
    expect(nav!.isWizardActive).toBe(false);
    act(() => nav!.startJourney(WELCOME_TOUR, "demo", { placement: "welcome" }));
    await waitFor(() => expect(at(router)).toEqual({ path: STOP_ONE, tour: "demo:dm-intro" }));
  });
});
