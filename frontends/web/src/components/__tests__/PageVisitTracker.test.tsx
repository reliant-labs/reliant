import { beforeEach, describe, expect, it, vi } from "vitest";
import { act, render, waitFor } from "@testing-library/react";
import {
  Outlet,
  RouterProvider,
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
} from "@tanstack/react-router";
import { setRuntimeConfig } from "@/test/runtimeConfig";

// The tracker rides the real trackEvent, so these tests also pin that the
// consent and dev gates apply to page_visited exactly as to every other event.

const consent = vi.hoisted(() => ({
  analyticsEnabled: true,
  crashReportingEnabled: true,
  known: true,
  listeners: new Set<(c: { analyticsEnabled: boolean; crashReportingEnabled: boolean }) => void>(),
}));
vi.mock("../../hooks/privacy-queries", () => ({
  privacyConsent: () => consent,
  privacyConsentKnown: () => consent.known,
  subscribePrivacyConsentCleared: () => () => {},
  subscribePrivacyConsent: (listener: (c: { analyticsEnabled: boolean; crashReportingEnabled: boolean }) => void) => {
    consent.listeners.add(listener);
    return () => consent.listeners.delete(listener);
  },
}));
/** The user's saved settings arriving, as loadPrivacySettings delivers them. */
const settingsLoad = (analyticsEnabled: boolean, crashReportingEnabled: boolean) => {
  consent.known = true;
  consent.analyticsEnabled = analyticsEnabled;
  consent.crashReportingEnabled = crashReportingEnabled;
  for (const listener of consent.listeners) listener({ analyticsEnabled, crashReportingEnabled });
};
vi.mock("../../lib/constants", () => ({ isDev: false }));
// With a control plane a tab has an org (lib/orgScope.ts).
vi.mock("../../services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../services/controlPlane/config")>()),
  hasControlPlane: true,
}));
vi.mock("@reliantlabs/forge-web-runtime", () => ({
  track: vi.fn(),
  analyticsOptedOut: () => false,
  optOutOfAnalytics: vi.fn(),
  setTelemetryUser: vi.fn(),
}));
vi.mock("@reliantlabs/forge-web-runtime/telemetry", () => ({
  setCrashReportUser: vi.fn(),
  setTelemetryAttributes: vi.fn(),
}));

import { track } from "@reliantlabs/forge-web-runtime";
import { beginSessionTransition, resetSessionOwnerForTests, setSessionOwner } from "../../lib/auth/sessionOwner";
import { nameTelemetryUser, resetAnalyticsGateForTests, startAnalyticsGate } from "../../lib/analyticsGate";
import { PageVisitTracker } from "../PageVisitTracker";
import { routeTemplate } from "../../lib/pageVisit";
import { resetShellForTests } from "../../lib/shell";
import { currentRouteOrgEpoch, routeOrgScopeHooks } from "../../lib/routeOrg";
import { bindActiveOrgUser, chooseActiveOrg, setEffectiveOrg } from "../../store/activeOrgStore";

function makeRouter(initial: string, firstVisitProps?: Record<string, string>) {
  const root = createRootRoute({
    component: () => (
      <>
        <PageVisitTracker firstVisitProps={firstVisitProps} />
        <Outlet />
      </>
    ),
  });
  const leaf = (path: string) =>
    createRoute({ getParentRoute: () => root, path, component: () => null });
  const layout = createRoute({
    getParentRoute: () => root,
    id: "_app",
    component: () => <Outlet />,
  });
  const index = createRoute({ getParentRoute: () => layout, path: "/", component: () => null });
  const project = createRoute({
    getParentRoute: () => layout,
    path: "project/$projectId",
    component: () => null,
  });
  const app = createRoute({
    getParentRoute: () => layout,
    path: "forge/p/$project",
    component: () => null,
  });
  return createRouter({
    routeTree: root.addChildren([
      layout.addChildren([index, project, app]),
      leaf("/settings"),
      leaf("/claim"),
    ]),
    history: createMemoryHistory({ initialEntries: [initial] }),
  });
}

const pageEvents = () =>
  vi.mocked(track).mock.calls.filter(([name]) => name === "product.page_visited");

describe("PageVisitTracker", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    consent.analyticsEnabled = true;
    consent.crashReportingEnabled = true;
    consent.known = true;
    setRuntimeConfig({ OTEL_ENDPOINT: "https://ingest.example.dev/k/rbk_x" });
  });

  it("sends the route template, never the URL with ids, query or hash", async () => {
    const router = makeRouter("/project/9f1c2d3e-secret-id?token=abc#rcl_claimtoken");
    render(<RouterProvider router={router} />);

    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", page_name: "/project/$projectId" });
    expect(JSON.stringify(vi.mocked(track).mock.calls)).not.toMatch(
      /9f1c2d3e|token=abc|rcl_claimtoken/,
    );
  });

  it("records the previous page on navigation and one event per visit", async () => {
    const router = makeRouter("/");
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", page_name: "/" });

    await act(() => router.navigate({ to: "/settings" }));
    await waitFor(() => expect(pageEvents()).toHaveLength(2));
    expect(pageEvents()[1][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", page_name: "/settings", previous_page: "/" });

    await act(() => router.navigate({ to: "/project/$projectId", params: { projectId: "abc" } }));
    await waitFor(() => expect(pageEvents()).toHaveLength(3));
    expect(pageEvents()[2][1]).toEqual({
      surface: "reliant", brand_journey: "reliant", brand_entry: "none",
      page_name: "/project/$projectId",
      previous_page: "/settings",
    });
  });

  it("stamps the entry props (the forge shell's landing handoff) on the first visit only", async () => {
    const router = makeRouter("/", { rid: "visitor_12345678", journey: "forge" });
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", rid: "visitor_12345678", journey: "forge", page_name: "/" });

    await act(() => router.navigate({ to: "/settings" }));
    await waitFor(() => expect(pageEvents()).toHaveLength(2));
    expect(pageEvents()[1][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", page_name: "/settings", previous_page: "/" });
  });

  it("says which brand the page load wears and what chose it, on every visit, the forge journey included", async () => {
    resetShellForTests("forge", "claim");
    try {
      const router = makeRouter("/settings");
      render(<RouterProvider router={router} />);
      await waitFor(() => expect(pageEvents()).toHaveLength(1));
      expect(pageEvents()[0][1]).toEqual({ surface: "forge", brand_journey: "forge", brand_entry: "claim", page_name: "/settings" });

      await act(() => router.navigate({ to: "/claim" }));
      await waitFor(() => expect(pageEvents()).toHaveLength(2));
      expect(pageEvents()[1][1]).toMatchObject({ brand_journey: "forge", brand_entry: "claim", previous_page: "/settings" });
    } finally {
      resetShellForTests();
    }
  });

  it("tags a visit to the forge tour's sample app sample=true, and no one's own app", async () => {
    const router = makeRouter("/forge/p/sample_shop");
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", page_name: "/forge/p/$project", sample: "true" });

    await act(() => router.navigate({ to: "/forge/p/$project", params: { project: "shop" } } as never));
    await waitFor(() => expect(pageEvents()).toHaveLength(2));
    expect(pageEvents()[1][1]).toEqual({ surface: "reliant", brand_journey: "reliant", brand_entry: "none", page_name: "/forge/p/$project", previous_page: "/forge/p/$project" });
  });

  it("does not count a search-only change as a visit", async () => {
    const router = makeRouter("/settings");
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(pageEvents()).toHaveLength(1));

    await act(() => router.navigate({ to: "/settings", search: { tab: "x" } as never }));
    expect(pageEvents()).toHaveLength(1);
  });

  it("sends nothing when the user has opted out of analytics", async () => {
    consent.analyticsEnabled = false;
    const router = makeRouter("/settings");
    render(<RouterProvider router={router} />);
    await act(() => router.navigate({ to: "/claim" }));

    expect(pageEvents()).toHaveLength(0);
  });

  it("sends nothing in a build with no telemetry endpoint", async () => {
    setRuntimeConfig({ OTEL_ENDPOINT: "" });
    render(<RouterProvider router={makeRouter("/settings")} />);
    await act(async () => {});

    expect(pageEvents()).toHaveLength(0);
  });
});

describe("routeTemplate", () => {
  it("keeps the root, trims a trailing slash, defaults an unmatched leaf to the root", () => {
    expect(routeTemplate("/")).toBe("/");
    expect(routeTemplate("/settings/")).toBe("/settings");
    expect(routeTemplate("/workflow/$workflowName")).toBe("/workflow/$workflowName");
    expect(routeTemplate(undefined)).toBe("/");
  });
});

describe("PageVisitTracker at startup, before the saved privacy settings load", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    resetSessionOwnerForTests();
    setSessionOwner("u_a");
    consent.known = false;
    consent.analyticsEnabled = true; // the default, until the settings load
    consent.crashReportingEnabled = true;
    setRuntimeConfig({ OTEL_ENDPOINT: "https://ingest.example.dev/k/rbk_x" });
  });

  it("holds nothing on the public demo's layer: the sample user's settings are not the visitor's", async () => {
    setRuntimeConfig({ OTEL_ENDPOINT: "/_otel", FIXTURES_SCENARIO: "shop", DEMO_LAYER: "true" });
    const router = makeRouter("/settings");
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0][1]).toEqual({ surface: "demo", brand_journey: "demo", brand_entry: "none", page_name: "/settings" });
    act(() => settingsLoad(false, false));
    expect(pageEvents()).toHaveLength(1);
  });

  it("drops the held visit when the settings load with analytics off and crash reporting on", async () => {
    const router = makeRouter("/settings");
    render(<RouterProvider router={router} />);
    await act(async () => {
      await router.load();
    });
    expect(pageEvents()).toHaveLength(0);
    act(() => settingsLoad(false, true));
    expect(pageEvents()).toHaveLength(0);
  });

  it("sends the held visit when the settings load with analytics on", async () => {
    const router = makeRouter("/settings");
    render(<RouterProvider router={router} />);
    await act(async () => {
      await router.load();
    });
    expect(pageEvents()).toHaveLength(0);
    act(() => settingsLoad(true, true));
    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0]![1]).toMatchObject({ page_name: "/settings" });
  });

  it("sends a held visit under the org it was made in, not the one switched to since", async () => {
    consent.known = false;
    bindActiveOrgUser("u_a");
    setEffectiveOrg("org_1");
    const router = makeRouter("/settings");
    render(<RouterProvider router={router} />);
    await waitFor(() => expect(router.state.status).toBe("idle"));

    chooseActiveOrg("org_2");
    act(() => settingsLoad(true, true));

    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    expect(pageEvents()[0]).toEqual(["product.page_visited", expect.anything(), { org: "org_1" }]);
    bindActiveOrgUser(null);
  });

  it.each(["replacement", "sign-out and return"])("drops held org visits after account %s with telemetry running", async (transition) => {
    resetAnalyticsGateForTests();
    try {
      consent.known = true;
      nameTelemetryUser("u_a");
      startAnalyticsGate()();
      consent.known = false; // this account's next settings load is still pending
      bindActiveOrgUser("u_a");
      setEffectiveOrg("org_1");
      const router = makeRouter("/settings");
      render(<RouterProvider router={router} />);
      await act(() => router.load());
      expect(pageEvents()).toHaveLength(0);

      beginSessionTransition();
      nameTelemetryUser(null);
      const nextUser = transition === "replacement" ? "u_b" : "u_a";
      setSessionOwner(nextUser);
      bindActiveOrgUser(nextUser);
      setEffectiveOrg("org_2");
      nameTelemetryUser(nextUser);
      await act(() => router.navigate({ to: "/claim" }));
      act(() => settingsLoad(true, true));

      expect(pageEvents()).toHaveLength(1);
      expect(pageEvents()[0]).toEqual([
        "product.page_visited",
        expect.objectContaining({ page_name: "/claim" }),
        { org: "org_2" },
      ]);
    } finally {
      resetAnalyticsGateForTests();
      bindActiveOrgUser(null);
    }
  });

  it("sends a signed-out visit after the first sign-in, once, naming no org", async () => {
    resetSessionOwnerForTests();
    const router = makeRouter("/claim", { rid: "visitor_12345678", journey: "forge" });
    render(<RouterProvider router={router} />);
    await act(() => router.load());

    setSessionOwner("u_new");
    bindActiveOrgUser("u_new");
    setEffectiveOrg("org_new");
    act(() => settingsLoad(true, true));

    expect(pageEvents()).toEqual([
      ["product.page_visited", expect.objectContaining({ page_name: "/claim", rid: "visitor_12345678", journey: "forge" })],
    ]);
    bindActiveOrgUser(null);
  });

  // The tracker is above every auth guard, so it can see the first page before
  // the saved session is restored.
  it("keeps a returning person's first visit, made before their session was restored", async () => {
    resetSessionOwnerForTests();
    const router = makeRouter("/", { rid: "visitor_12345678" });
    render(<RouterProvider router={router} />);
    await act(() => router.load());

    setSessionOwner("u_a");
    bindActiveOrgUser("u_a");
    setEffectiveOrg("org_1");
    await act(() => router.navigate({ to: "/settings" }));
    act(() => settingsLoad(true, true));

    expect(pageEvents()).toEqual([
      ["product.page_visited", expect.objectContaining({ page_name: "/", rid: "visitor_12345678" })],
      ["product.page_visited", expect.objectContaining({ page_name: "/settings" }), { org: "org_1" }],
    ]);
    bindActiveOrgUser(null);
  });

  it("names no org on a visit made while the account is changing", async () => {
    const router = makeRouter("/");
    bindActiveOrgUser("u_a");
    setEffectiveOrg("org_1");
    render(<RouterProvider router={router} />);
    await act(() => router.load());

    // Nobody's page now, though the org store still holds A's org.
    beginSessionTransition();
    await act(() => router.navigate({ to: "/settings" }));
    setSessionOwner("u_b");
    bindActiveOrgUser("u_b");
    act(() => settingsLoad(true, true));

    // A's own first visit is gone with A.
    expect(pageEvents()).toEqual([["product.page_visited", expect.objectContaining({ page_name: "/settings" })]]);
    bindActiveOrgUser(null);
  });

  it("names the org of the page just committed, never the one navigated from", async () => {
    consent.known = true;
    bindActiveOrgUser("u_a");
    const root = createRootRoute({
      ...routeOrgScopeHooks,
      component: () => (
        <>
          <PageVisitTracker />
          <Outlet />
        </>
      ),
    });
    const orgLayout = createRoute({
      getParentRoute: () => root,
      path: "/o/$org",
      beforeLoad: ({ params }) => ({
        orgRoute: { kind: "member" as const, org: { id: params.org, slug: params.org } },
        orgRouteEpoch: currentRouteOrgEpoch(),
      }),
      component: () => <Outlet />,
    });
    const projects = createRoute({ getParentRoute: () => orgLayout, path: "projects", component: () => null });
    const runs = createRoute({ getParentRoute: () => orgLayout, path: "runs", component: () => null });
    const router = createRouter({
      routeTree: root.addChildren([orgLayout.addChildren([projects, runs])]),
      history: createMemoryHistory({ initialEntries: ["/o/org_1/projects"] }),
    });
    const host = globalThis as { __RELIANT_ROUTER?: unknown };
    host.__RELIANT_ROUTER = router;

    render(<RouterProvider router={router} />);
    await waitFor(() => expect(pageEvents()).toHaveLength(1));
    await act(() => router.navigate({ to: "/o/$org/runs", params: { org: "org_2" } }));
    await waitFor(() => expect(pageEvents()).toHaveLength(2));

    expect(pageEvents().map((call) => call[2])).toEqual([{ org: "org_1" }, { org: "org_2" }]);
    delete host.__RELIANT_ROUTER;
    bindActiveOrgUser(null);
  });
});
