// Copyright (c) 2026 Reliant Labs

/**
 * The observability reads over a set of apps (hooks/appSet.tsx) merge the
 * members' answers into one app's: every item once, a name two members both
 * use shown `app/name`, every other name as is.
 */

import { describe, expect, it } from "vitest";

import type { DashboardSummary } from "@/services/controlPlane/observability/dashboardTypes";
import type { Runbook } from "@/services/controlPlane/observability/runbooksTypes";
import { hubsOf, landingOf } from "@/components/Forge/Observability/Dashboards/dashboardHubs";

import { mergeDashboardIndexes } from "../dashboard-queries";
import { mergeRunbookPages, runbookApp, runbookLabel } from "../runbook-queries";

const summary = (app: string, key: string, over: Partial<DashboardSummary> = {}): DashboardSummary =>
  ({
    ref: { kind: "release", projectId: app, key },
    source: "generated",
    title: `${app}: ${key}`,
    description: "",
    readOnly: true,
    starred: false,
    lastViewedAtMs: null,
    panelCount: 4,
    previewPanels: [],
    release: null,
    workspace: null,
    category: "",
    ...over,
  }) as DashboardSummary;

const orgView = summary("", "org-llm", { source: "builtin", title: "LLM usage", category: "billing", viewKind: "llm-usage", ref: { kind: "builtin", projectId: "", key: "org-llm" } });

describe("mergeDashboardIndexes", () => {
  const results = [
    { app: "shop", data: { dashboards: [summary("shop", "overview"), summary("shop", "checkout", { source: "repo", title: "Checkout funnel" }), orgView], canWrite: false } },
    {
      app: "billing",
      data: {
        dashboards: [summary("billing", "overview"), summary("billing", "checkout", { source: "repo", title: "Checkout funnel" }), summary("billing", "invoices", { source: "repo", title: "Invoices" }), orgView],
        canWrite: true,
      },
    },
  ];
  const merged = mergeDashboardIndexes(results, "shop");

  it("lists a provided dashboard once for the whole set, each member's own once each", () => {
    expect(merged.dashboards.map((d) => `${d.ref.projectId}/${d.ref.key}`)).toEqual(["shop/overview", "shop/checkout", "/org-llm", "billing/checkout", "billing/invoices"]);
  });

  it("titles each as its app does, qualifying only an own title two apps share", () => {
    expect(merged.dashboards.map((d) => d.title)).toEqual(["Overview", "shop/Checkout funnel", "LLM usage", "billing/Checkout funnel", "Invoices"]);
  });

  it("stands the focus app's row for a provided dashboard, in the list's own order", () => {
    const fromBilling = mergeDashboardIndexes(results, "billing");
    expect(fromBilling.dashboards.map((d) => `${d.ref.projectId}/${d.ref.key}`)).toEqual(["billing/overview", "shop/checkout", "/org-llm", "billing/checkout", "billing/invoices"]);
  });

  it("offers authoring when any member allows it", () => {
    expect(merged.canWrite).toBe(true);
  });
});

describe("hubs over a set of apps", () => {
  const product = (app: string, key: string) => summary(app, key, { group: "product" });
  const dashboards = [product("shop", "users"), product("shop", "product"), product("billing", "users")];

  it("keeps each member's tab, naming a shared label by its app", () => {
    const hub = hubsOf(dashboards, "shop").find((candidate) => candidate.id === "product");
    expect(hub?.tabs.map((tab) => `${tab.ref.projectId}:${tab.label}`)).toEqual(["shop:shop/Users", "billing:billing/Users", "shop:Product"]);
  });

  it("is one app's hub, unchanged, for one app", () => {
    const hub = hubsOf([product("shop", "users"), product("shop", "product")], "shop").find((candidate) => candidate.id === "product");
    expect(hub?.tabs.map((tab) => tab.label)).toEqual(["Users", "Product"]);
  });

  it("leaves no member's card out of the landing", () => {
    const landing = landingOf([summary("shop", "workloads", { group: "platform" }), summary("billing", "workloads", { group: "platform" })], "shop");
    expect(landing.cards.map((card) => (card.kind === "dashboard" ? card.dashboard.ref.projectId : card.id))).toEqual(["shop", "billing"]);
  });
});

describe("mergeRunbookPages", () => {
  const page = (name: string): Runbook => ({ id: name, name, description: "", kind: "alert", binds: {}, links: [], store: "hosted", revision: null, createdMs: 0, updatedMs: 0, archivedMs: 0, archiveNote: "", matched: [] }) as unknown as Runbook;
  const merged = mergeRunbookPages([
    { app: "shop", data: [page("alerts/error-rate"), page("services/api")] },
    { app: "billing", data: [page("alerts/error-rate")] },
  ]);

  it("tags each page with its app, and names a page two apps have by its app", () => {
    expect(merged.map((p) => [runbookApp(p), p.name, runbookLabel(p)])).toEqual([
      ["shop", "alerts/error-rate", "shop/alerts/error-rate"],
      ["shop", "services/api", "services/api"],
      ["billing", "alerts/error-rate", "billing/alerts/error-rate"],
    ]);
  });

  it("is the page's own name outside a set", () => {
    expect(runbookLabel(page("services/api"))).toBe("services/api");
  });
});
