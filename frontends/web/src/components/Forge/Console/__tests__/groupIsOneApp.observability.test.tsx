// Copyright (c) 2026 Reliant Labs

/**
 * A GROUP OF APPS IS ONE APP: Observability (dev-docs/design/group-console.md).
 *
 * Each Observability page over the fixture group Storefront renders the
 * one-app page (its own test id) with no group-only UI, and shows every
 * member's items. The split world (shop `api`, billing `inventory`, search
 * `worker`) shows the union; the full world (every app runs all three) shows
 * a name two members use qualified, `billing/api`, in the cell the one-app
 * page already has, and a picked `billing/api` reads billing alone.
 */

import { screen, waitFor, within } from "@testing-library/react";
import { beforeAll, describe, expect, it, vi } from "vitest";

import { groupOnlyIds, openConsole, stubResizeObserver } from "./groupHarness";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
// jsdom lays nothing out: the log and trace lists draw every row.
vi.mock("@tanstack/react-virtual", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.virtual());
// A control plane to read (the pack answers it), as the preview's config names one.
vi.mock("@/services/controlPlane/config", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/config")>()),
  CONTROL_PLANE_API_URL: "https://cp.test.invalid",
}));
// The telemetry reads' org: the pack's (jsdom has no app router for the tab's org to settle on).
vi.mock("@/services/controlPlane/orgs", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/services/controlPlane/orgs")>()),
  currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG,
}));

const T = { timeout: 20_000 };
const SERVICES = ["api", "inventory", "worker"];
const QUALIFIED = ["shop/api", "billing/api", "search/api"];

/** The options of a service picker. */
const optionsOf = (id: string) => [...(screen.getByTestId(id) as HTMLSelectElement).options].map((option) => option.value).filter(Boolean);

/** The page `page` of the group, its test id rendered and no group-only UI. */
async function openGroup(page: string, testId: string, opts: { world?: "split" | "full"; search?: string } = {}) {
  const view = openConsole(`observability${page ? `/${page}` : ""}`, "group", opts);
  const root = await screen.findByTestId(testId, {}, T);
  return { view, root };
}

describe("Observability over a group is the one-app Observability over the union of its apps", () => {
  beforeAll(stubResizeObserver);

  it("Overview: every member's services, endpoints once each, the graph's boxes once each", async () => {
    const { view, root } = await openGroup("", "obs-overview");
    await waitFor(() => {
      for (const name of SERVICES) expect(within(screen.getByTestId("obs-overview-services")).getByTestId(`obs-overview-service-${name}`)).toBeInTheDocument();
    }, T);
    // A method is one endpoint, not one per member.
    await waitFor(() => expect(within(screen.getByTestId("obs-overview-slowest")).getAllByTestId("obs-overview-endpoint-Checkout")).toHaveLength(1), T);
    expect(within(root).queryByText(/^shop$/)).toBeNull();
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Overview, full world: Top errors names a colliding service by its app", async () => {
    const { view } = await openGroup("", "obs-overview", { world: "full" });
    await waitFor(() => expect(within(screen.getByTestId("obs-overview-errors")).getByText(/shop\/api · prod/)).toBeInTheDocument(), T);
    view.unmount();
  }, 60_000);

  it("Errors (led): the one-app lead, every member's issues, a colliding service by its app", async () => {
    const { view } = await openGroup("errors", "lead-errors", { world: "full" });
    await waitFor(() => expect(screen.getByTestId("lead-featured-issue").textContent).toContain("shop/api"), T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Errors (all filters): the one-app list, the service picker qualified", async () => {
    const { view } = await openGroup("errors", "obs-errors", { world: "full", search: "isort=last" });
    await waitFor(() => expect(optionsOf("obs-errors-service")).toEqual(expect.arrayContaining(QUALIFIED)), T);
    expect(optionsOf("obs-errors-service")).not.toContain("api");
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("One issue: the one-app issue page, its service named by its app", async () => {
    const lead = await openGroup("errors", "lead-errors", { world: "full" });
    const issueId = (await screen.findByTestId("lead-featured-issue", {}, T)).getAttribute("data-issue-id")!;
    lead.view.unmount();
    const { view } = await openGroup("errors", "obs-issue", { world: "full", search: `issue=${encodeURIComponent(issueId)}` });
    const issue = await screen.findByTestId("obs-issue-header", {}, T);
    await waitFor(() => expect(within(issue.parentElement!).getAllByText(/shop\/api/).length).toBeGreaterThan(0), T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Logs: every member's records; the picker lists `app/name` on a collision and reads that member alone", async () => {
    const split = await openGroup("logs", "obs-logs");
    await waitFor(() => expect(optionsOf("obs-service-filter")).toEqual(expect.arrayContaining(SERVICES)), T);
    expect(groupOnlyIds(split.view.container)).toEqual([]);
    split.view.unmount();

    const full = await openGroup("logs", "obs-logs", { world: "full", search: "service=billing%2Fapi" });
    await waitFor(() => expect(optionsOf("obs-service-filter")).toEqual(expect.arrayContaining(QUALIFIED)), T);
    expect(optionsOf("obs-service-filter")).not.toContain("api");
    const rows = await screen.findAllByTestId("obs-log-row", {}, T);
    // billing's api alone: every row is billing's, none shop's or search's.
    await waitFor(() => {
      const services = new Set(screen.getAllByTestId("obs-log-row").map((row) => row.textContent ?? ""));
      expect([...services].every((text) => text.includes("billing/api"))).toBe(true);
    }, T);
    expect(rows.length).toBeGreaterThan(0);
    full.view.unmount();
  }, 60_000);

  it("Traces (led): every member's slowest requests, a colliding root service named by its app", async () => {
    const { view } = await openGroup("traces", "lead-traces", { world: "full" });
    await waitFor(() => {
      const text = screen.getByTestId("lead-traces").textContent ?? "";
      for (const name of QUALIFIED) expect(text).toContain(name);
    }, T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Traces (chart and filters): one list of every member's traces, the picker qualified", async () => {
    const { view } = await openGroup("traces", "obs-traces", { world: "full", search: "range=1h" });
    await waitFor(() => expect(optionsOf("obs-service-filter")).toEqual(expect.arrayContaining(QUALIFIED)), T);
    await waitFor(() => {
      const text = screen.getByTestId("obs-traces").textContent ?? "";
      for (const name of QUALIFIED) expect(text).toContain(name);
    }, T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Traces, picked: `billing/api` reads billing's traces alone", async () => {
    const { view } = await openGroup("traces", "obs-traces", { world: "full", search: "range=1h&service=billing%2Fapi" });
    const rowsText = () => screen.getAllByTestId("obs-trace-row").map((row) => row.textContent ?? "").join("\n");
    await waitFor(() => expect(rowsText()).toContain("billing/api"), T);
    const text = rowsText();
    expect(text).not.toContain("shop/api");
    expect(text).not.toContain("search/api");
    view.unmount();
  }, 60_000);

  it("One trace: the one-app trace page, its spans' services named by their app", async () => {
    const lead = await openGroup("traces", "lead-traces", { world: "full" });
    const traceId = (await screen.findByTestId("lead-slowest-trace", {}, T)).getAttribute("data-trace-id")!;
    lead.view.unmount();
    const { view } = await openGroup("traces", "trace-detail", { world: "full", search: `trace=${encodeURIComponent(traceId)}` });
    const detail = await screen.findByTestId("trace-detail", {}, T);
    await waitFor(() => expect(detail.textContent).toMatch(/(shop|billing|search)\/api/), T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Sessions: the one-app lead and list, the split world's visits once each", async () => {
    const lead = await openGroup("sessions", "lead-sessions");
    // Only shop runs a frontend in the split world: its visits, none repeated per member.
    await waitFor(() => expect(lead.root.textContent).toContain("Other visits"), T);
    expect(lead.root.textContent).not.toMatch(/billing_cus_|search_cus_/);
    expect(groupOnlyIds(lead.view.container)).toEqual([]);
    lead.view.unmount();
    const { view } = await openGroup("sessions", "obs-sessions", { search: "range=24h" });
    await screen.findByTestId("obs-sessions-list", {}, T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Metrics: the one-app explorer", async () => {
    const { view } = await openGroup("metrics", "metrics-toolbar");
    await screen.findByTestId("metrics-catalog", {}, T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Profiles: the picker lists `app/name` on a collision", async () => {
    const { view } = await openGroup("profiles", "obs-profiles", { world: "full" });
    await waitFor(() => expect(optionsOf("obs-profile-service")).toEqual(expect.arrayContaining(QUALIFIED)), T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Alerts: the one-app page, the firing alert listed once", async () => {
    const { view } = await openGroup("alerts", "obs-alerts");
    const firing = await screen.findByTestId("obs-alerts-firing", {}, T);
    await waitFor(() => expect(within(firing).getAllByText("OrdersErrorRateHigh")).toHaveLength(1), T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("AI sessions: the one-app list", async () => {
    const { view } = await openGroup("ai", "obs-ai-sessions");
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Service graph: every member's services, each box once", async () => {
    const { view } = await openGroup("graph", "graph-view");
    await waitFor(() => {
      const text = screen.getByTestId("graph-view").textContent ?? "";
      for (const name of SERVICES) expect(text).toContain(name);
    }, T);
    expect(screen.getByTestId("graph-view").textContent).not.toContain("billing/api");
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("RPC explorer: each method one row, every member's methods", async () => {
    const { view } = await openGroup("rpc", "rpc-explorer");
    await waitFor(() => {
      expect(screen.getAllByTestId("rpc-row-orders.v1.OrdersService/CreateOrder")).toHaveLength(1);
      expect(screen.getAllByTestId("rpc-row-inventory.v1.InventoryService/Reserve")).toHaveLength(1);
    }, T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("Runbooks: one index of every member's pages, merged by name, a shared name by its app, each opening in its app", async () => {
    const { view } = await openGroup("runbooks", "runbooks-index");
    await waitFor(() => {
      for (const name of ["services/api", "services/inventory", "services/worker"]) expect(screen.getByTestId(`runbook-row-${name}`)).toBeInTheDocument();
    }, T);
    expect(screen.getAllByTestId("runbook-row-dependencies/postgres")).toHaveLength(2);
    expect(screen.getByText("shop/dependencies/postgres")).toBeInTheDocument();
    expect(screen.getByText("billing/dependencies/postgres")).toBeInTheDocument();
    const inventory = screen.getByTestId("runbook-row-services/inventory");
    expect(within(inventory).getAllByRole("link")[0]).toHaveAttribute("href", expect.stringContaining("/forge/p/billing/observability/runbooks/services/inventory"));
    expect(screen.queryByText(/Load more runbooks/)).toBeNull();
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);

  it("One runbook: its member's page", async () => {
    const view = openConsole("/forge/p/billing/observability/runbooks/services/inventory", "group");
    const page = await screen.findByTestId("runbook-header", {}, T);
    await waitFor(() => expect(page.textContent).toContain("services/inventory"), T);
    expect(groupOnlyIds(view.container)).toEqual([]);
    view.unmount();
  }, 60_000);
});
