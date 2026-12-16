// Copyright (c) 2026 Reliant Labs

/**
 * Observability and Experiments writes over the group Storefront are the
 * PICKED member's (review of reliant#4623, missing tests 5), each asserted on
 * the request the transport received, from the group's pages (the URL's app
 * is shop):
 *
 *   Dashboards   a blank dashboard, an imported one and a template's copy,
 *                created in billing: billing's project, billing's prod id
 *   Runbooks     a new page in billing, and an edit of billing's own page
 *   Experiments  a new change in billing: billing's prod id
 *
 * and no request carries a synthetic `appset:` environment id.
 */

import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { DashboardSource } from "@/gen/controlplane/services/dashboard/v1/dashboard_pb";

import { harnessUrl, openConsole, stubResizeObserver } from "./groupHarness";
import { answer, expectNoSyntheticIds, resetWire, sentTo } from "./groupWrites";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@/services/controlPlane/config", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/config")>()), CONTROL_PLANE_API_URL: "https://cp.test.invalid" }));
vi.mock("@/services/controlPlane/orgs", async (o) => ({ ...(await o<typeof import("@/services/controlPlane/orgs")>()), currentOrgId: async () => (await import("@/fixtures/shop/shopStory")).DEMO_ORG }));
vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o<typeof import("@/lib/connect")>()));

const WAIT = { timeout: 20_000 };

/** The saved dashboard a create or a copy answers with, named by the request. */
const savedAs = (req: Record<string, unknown>) => {
  const key = String(req.slug || "copied");
  return { summary: { ref: { source: DashboardSource.WORKSPACE, projectId: String(req.projectId), key }, source: DashboardSource.WORKSPACE, title: String(req.title || key) }, version: { version: 1, current: true } };
};

/** Pick `app` in the dialog's App field. */
function pickApp(app: string) {
  const picker = screen.getByTestId("app-picker-field");
  fireEvent.change(within(picker).getByRole("combobox"), { target: { value: app } });
}

/** The console's path after a write navigated. */
const pathNow = () => harnessUrl().pathname;

describe("Dashboards over a group: a new dashboard is the picked app's", () => {
  beforeAll(stubResizeObserver);
  beforeEach(() => {
    resetWire();
    answer("DashboardService/SaveDashboard", savedAs);
    answer("DashboardService/SaveAsCopy", savedAs);
  });
  afterEach(expectNoSyntheticIds);

  it("blank: billing's project, billing's prod", async () => {
    const group = openConsole("observability/dashboards", "group");
    fireEvent.click(await screen.findByTestId("dashboards-gallery-new", {}, WAIT));
    fireEvent.change(await screen.findByTestId("dashboard-new-title", {}, WAIT), { target: { value: "Payments" } });
    pickApp("billing");
    fireEvent.click(screen.getByTestId("dashboard-create-confirm"));
    await waitFor(() => expect(sentTo("DashboardService/SaveDashboard")).toHaveLength(1), WAIT);
    expect(sentTo("DashboardService/SaveDashboard")[0]).toMatchObject({ projectId: "billing", slug: "payments", envScope: { envIds: ["billing_env-prod"] } });
    await waitFor(() => expect(pathNow()).toMatch(/^\/forge\/p\/billing\//), WAIT);
    group.unmount();
  }, 90_000);

  it("import: billing's project, billing's prod", async () => {
    const group = openConsole("observability/dashboards", "group");
    fireEvent.click(await screen.findByTestId("dashboards-new", {}, WAIT));
    fireEvent.click(await screen.findByTestId("dashboards-new-import", {}, WAIT));
    const json = JSON.stringify({ id: "ledger-health", title: "Ledger health", panels: [] });
    // jsdom's File has no text(): the dialog reads the file through it.
    const file = Object.assign(new File([json], "ledger-health.json", { type: "application/json" }), { text: async () => json });
    fireEvent.change(await screen.findByTestId("dashboard-import-file", {}, WAIT), { target: { files: [file] } });
    await waitFor(() => expect(screen.getByTestId("dashboard-new-title")).toHaveValue("Ledger health"), WAIT);
    pickApp("billing");
    fireEvent.click(screen.getByTestId("dashboard-create-confirm"));
    await waitFor(() => expect(sentTo("DashboardService/SaveDashboard")).toHaveLength(1), WAIT);
    expect(sentTo("DashboardService/SaveDashboard")[0]).toMatchObject({ projectId: "billing", slug: "ledger-health", envScope: { envIds: ["billing_env-prod"] } });
    group.unmount();
  }, 90_000);

  it("a template's copy: billing's project, billing's prod", async () => {
    const group = openConsole("observability/dashboards", "group");
    fireEvent.click(await screen.findByTestId("dashboards-template-rpc-latency", {}, WAIT));
    await screen.findByTestId("dashboard-copy-title", {}, WAIT);
    pickApp("billing");
    fireEvent.click(screen.getByTestId("dashboard-copy-confirm"));
    await waitFor(() => expect(sentTo("DashboardService/SaveAsCopy")).toHaveLength(1), WAIT);
    expect(sentTo("DashboardService/SaveAsCopy")[0]).toMatchObject({ projectId: "billing", from: { key: "rpc-latency" }, envScope: { envIds: ["billing_env-prod"] } });
    await waitFor(() => expect(pathNow()).toMatch(/^\/forge\/p\/billing\//), WAIT);
    group.unmount();
  }, 90_000);
});

describe("Runbooks over a group: a page is saved as its app's", () => {
  beforeAll(stubResizeObserver);
  beforeEach(() => {
    resetWire();
    answer("RunbooksService/PutPage", (req) => {
      const name = /^name:\s*(\S+)/m.exec(String(req.content))?.[1] ?? "untitled";
      return { page: { id: `${String(req.projectId)}-rb-new`, projectId: String(req.projectId), name, revision: { id: "rev-2", number: 2, content: String(req.content) } } };
    });
  });
  afterEach(expectNoSyntheticIds);

  it("a new page, in billing", async () => {
    const group = openConsole("observability/runbooks", "group");
    fireEvent.click(await screen.findByTestId("runbooks-new", {}, WAIT));
    const create = await screen.findByTestId("runbooks-create", {}, WAIT);
    pickApp("billing");
    const content = within(create).getByTestId("runbook-editor-content") as HTMLTextAreaElement;
    fireEvent.change(content, { target: { value: content.value.replace(/^name:.*$/m, "name: services/ledger") } });
    fireEvent.click(within(create).getByTestId("runbook-editor-save"));
    await waitFor(() => expect(sentTo("RunbooksService/PutPage")).toHaveLength(1), WAIT);
    expect(sentTo("RunbooksService/PutPage")[0]).toMatchObject({ projectId: "billing" });
    expect(String(sentTo("RunbooksService/PutPage")[0]!.baseRevisionId ?? "")).toBe("");
    await waitFor(() => expect(pathNow()).toBe("/forge/p/billing/observability/runbooks/services/ledger"), WAIT);
    group.unmount();
  }, 90_000);

  it("an edit of billing's page, on top of billing's revision", async () => {
    const group = openConsole("/forge/p/billing/observability/runbooks/services/inventory", "group");
    await screen.findByTestId("runbook-header", {}, WAIT);
    fireEvent.click(await screen.findByTestId("runbook-edit", {}, WAIT));
    const content = (await screen.findByTestId("runbook-editor-content", {}, WAIT)) as HTMLTextAreaElement;
    fireEvent.change(content, { target: { value: `${content.value}\n3. Billing's own step.\n` } });
    fireEvent.click(screen.getByTestId("runbook-editor-save"));
    await waitFor(() => expect(sentTo("RunbooksService/PutPage")).toHaveLength(1), WAIT);
    expect(sentTo("RunbooksService/PutPage")[0]).toMatchObject({ projectId: "billing", baseRevisionId: "billing-rb-services-inventory-r1" });
    group.unmount();
  }, 90_000);
});

describe("Experiments over a group: a new change is the picked app's", () => {
  beforeAll(stubResizeObserver);
  beforeEach(resetWire);
  afterEach(expectNoSyntheticIds);

  it("New change in billing: billing's prod id, and its page is billing's", async () => {
    answer("ChangesService/CreateChange", (req) => ({ change: { id: "chg-new", environmentId: String(req.environmentId), key: String(req.key) } }));
    const group = openConsole("experiments", "group");
    await screen.findByTestId("change-row-express-checkout", {}, WAIT);
    fireEvent.click(screen.getByRole("button", { name: /New change/ }));
    await screen.findByTestId("app-picker-field", {}, WAIT);
    pickApp("billing");
    fireEvent.change(screen.getByTestId("new-change-key"), { target: { value: "checkout.payment_retry" } });
    const env = screen.getByTestId("new-change-env") as HTMLSelectElement;
    const prod = [...env.options].find((option) => option.textContent === "prod");
    expect(prod).toBeDefined();
    fireEvent.change(env, { target: { value: prod!.value } });
    fireEvent.click(screen.getByTestId("new-change-submit"));
    await waitFor(() => expect(sentTo("ChangesService/CreateChange")).toHaveLength(1), WAIT);
    expect(sentTo("ChangesService/CreateChange")[0]).toMatchObject({ environmentId: "billing_env-prod", key: "checkout.payment_retry" });
    await waitFor(() => expect(pathNow()).toMatch(/^\/forge\/p\/billing\/experiments\/chg-new/), WAIT);
    group.unmount();
  }, 90_000);
});
