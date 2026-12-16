// Copyright (c) 2026 Reliant Labs

/**
 * A GROUP OF APPS IS ONE APP: Dashboards and Analytics (owner, 2026-12-16;
 * dev-docs/design/group-console.md).
 *
 * The real console over the fixture group Storefront (split world) against
 * shop alone. A dashboard forge or Reliant provides (generated, built-in) is
 * the same dashboard in every app: ONE row, and opening it reads the whole
 * set. A member's own (repo, workspace) is one row each, `app/Title` only on
 * a title two members share (fixtures/shop/group/dashboards.ts: billing's
 * "Payment provider" is shop's title too), and it reads its own app alone.
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";

import { ObservabilityService } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { groupTweak } from "@/fixtures/shop/multiApp";

import { groupOnlyIds, openConsole, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const WAIT = { timeout: 20_000 };

/** The apps a panel read reached (every QueryPanel answer passes each app it was routed to). */
const panelApps = new Set<string>();
groupTweak(ObservabilityService, "QueryPanel", (app, answer) => {
  panelApps.add(app.app);
  return answer;
});

/** The gallery's card titles (each card's link is named by it). */
function cardTitles(): string[] {
  return within(screen.getByTestId("dashboards-gallery"))
    .queryAllByRole("link")
    .map((link) => link.getAttribute("aria-label") ?? "");
}

describe("the group's dashboards and analytics are one app's", () => {
  beforeAll(stubResizeObserver);
  afterEach(() => panelApps.clear());

  it("Dashboards: one list, each built-in once, every member's own", async () => {
    const one = openConsole("observability/dashboards", "one");
    await screen.findByTestId("console-dashboards", {}, WAIT);
    await waitFor(() => expect(cardTitles()).toContain("Payment provider"), WAIT);
    const mine = cardTitles();
    one.unmount();

    const group = openConsole("observability/dashboards", "group");
    await screen.findByTestId("console-dashboards", {}, WAIT);
    await waitFor(() => expect(cardTitles()).toContain("Invoice runs"), WAIT);
    const all = cardTitles();
    // Built-ins and hubs: once each, exactly as one app lists them.
    for (const title of ["Overview", "Product analytics", "Services", "Releases", "Workloads"]) {
      expect(mine.filter((t) => t === title)).toHaveLength(1);
      expect(all.filter((t) => t === title)).toHaveLength(1);
    }
    expect(all.some((t) => /^(shop|billing|search)\/(Overview|Releases|Workloads)$/.test(t))).toBe(false);
    // Every member's own: a shared title qualified, the rest as their app titles them.
    for (const title of ["shop/Payment provider", "billing/Payment provider", "Invoice runs", "Search funnel", "Index freshness", "Checkout funnel"]) expect(all).toContain(title);
    expect(all.some((t) => t.startsWith("search:") || t.startsWith("billing:") || t.startsWith("shop:"))).toBe(false);
    expect(screen.getByTestId("console-dashboards").textContent).not.toMatch(/dashboards in shop/);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("A built-in dashboard: one page, reading the whole set", async () => {
    const group = openConsole("observability/dashboards/release/overview", "group");
    await screen.findByTestId("dashboard-view", {}, WAIT);
    await waitFor(() => expect([...panelApps].sort()).toEqual(["billing", "search", "shop"]), WAIT);
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Overview");
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("A member's own dashboard: its own page, reading its own app alone", async () => {
    const group = openConsole("/forge/p/billing/observability/dashboards/workspace/payments-provider", "group");
    await screen.findByTestId("dashboard-view", {}, WAIT);
    await waitFor(() => expect(panelApps.size).toBeGreaterThan(0), WAIT);
    expect([...panelApps]).toEqual(["billing"]);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  /** The hub's tab labels as the page draws them (tabs, or a picker beyond a row's worth); [] with no hub row. */
  const hubLabels = () => [...document.querySelectorAll('[data-testid="dashboard-hub-tabs"] [role="tab"], [data-testid="dashboard-hub-picker"] option')].map((el) => el.textContent ?? "");

  for (const [hub, path] of [
    ["Product analytics", "observability/dashboards/release/users"],
    ["Services", "observability/dashboards/release/service-orders"],
  ] as const) {
    it(`The ${hub} hub: one app's tabs, reading the whole set`, async () => {
      const one = openConsole(path, "one");
      await screen.findByTestId("dashboard-view", {}, WAIT);
      await waitFor(() => expect(panelApps.size).toBeGreaterThan(0), WAIT);
      const heading = screen.getByRole("heading", { level: 1 }).textContent;
      const mine = hubLabels();
      one.unmount();
      panelApps.clear();

      const group = openConsole(path, "group");
      await screen.findByTestId("dashboard-view", {}, WAIT);
      await waitFor(() => expect([...panelApps].sort()).toEqual(["billing", "search", "shop"]), WAIT);
      expect(screen.getByRole("heading", { level: 1 }).textContent).toBe(heading);
      expect(hubLabels()).toEqual(mine);
      expect(groupOnlyIds(group.container)).toEqual([]);
      group.unmount();
    }, 60_000);
  }

  it("New dashboard and a template: the one-app dialogs, plus the one app picker", async () => {
    const one = openConsole("observability/dashboards", "one");
    fireEvent.click(await screen.findByTestId("dashboards-gallery-new", {}, WAIT));
    await screen.findByTestId("dashboard-new-title", {}, WAIT);
    expect(screen.queryByTestId("app-picker-field")).toBeNull();
    one.unmount();

    const group = openConsole("observability/dashboards", "group");
    fireEvent.click(await screen.findByTestId("dashboards-gallery-new", {}, WAIT));
    await screen.findByTestId("dashboard-new-title", {}, WAIT);
    const picker = screen.getByTestId("app-picker-field");
    expect(within(picker).getAllByRole("option").map((o) => (o as HTMLOptionElement).value)).toEqual(expect.arrayContaining(["shop", "billing", "search"]));
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
    group.unmount();

    const fromTemplate = openConsole("observability/dashboards", "group");
    fireEvent.click(await screen.findByTestId("dashboards-template-rpc-latency", {}, WAIT));
    await waitFor(() => expect(screen.getByTestId("app-picker-field")).toBeInTheDocument(), WAIT);
    expect(groupOnlyIds(fromTemplate.container)).toEqual([]);
    fromTemplate.unmount();
  }, 60_000);

  for (const tab of ["overview", "users", "product", "acquisition"] as const) {
    it(`Analytics ${tab}: the one-app tab, its dashboard over the whole set`, async () => {
      const group = openConsole(tab === "overview" ? "analytics" : `analytics/${tab}`, "group");
      await screen.findByTestId("console-analytics", {}, WAIT);
      await screen.findByTestId("dashboard-view", {}, WAIT);
      await waitFor(() => expect([...panelApps].sort()).toEqual(["billing", "search", "shop"]), WAIT);
      expect(groupOnlyIds(group.container)).toEqual([]);
      group.unmount();
    }, 60_000);
  }

  it("Analytics events: every member's metrics, from each one's services", async () => {
    const group = openConsole("analytics/events", "group");
    const page = await screen.findByTestId("console-analytics", {}, WAIT);
    await waitFor(() => {
      for (const name of ["orders.created", "nats.consumer.pending"]) expect(within(page).getByText(name)).toBeInTheDocument();
    }, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  it("Site insights speed: the one-app page over every member's sites", async () => {
    const group = openConsole("site-insights", "group");
    await screen.findByTestId("console-site-insights", {}, WAIT);
    await screen.findByTestId("speed-insights-routes", {}, WAIT);
    expect(groupOnlyIds(group.container)).toEqual([]);
    group.unmount();
  }, 60_000);

  for (const [view, testId] of [
    ["seo", "site-insights-seo-routes"],
    ["accessibility", "site-audit-a11y-counts"],
  ] as const) {
    it(`Site insights ${view}: the member's site's audit, as one app reads it`, async () => {
      const group = openConsole(`site-insights/${view}`, "group");
      await screen.findByTestId("console-site-insights", {}, WAIT);
      await screen.findByTestId(testId, {}, WAIT);
      expect(groupOnlyIds(group.container)).toEqual([]);
      group.unmount();
    }, 60_000);
  }
});
