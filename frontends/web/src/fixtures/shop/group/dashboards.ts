// Copyright (c) 2026 Reliant Labs

/**
 * The group world's dashboards story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 *   generated   forge titles an app's generated dashboards "<app>: …": each
 *               app's are its own name's (shop's pack says "shop: …").
 *   own         each app's repo and workspace dashboards are its own story;
 *               billing's "Payment provider" shares shop's title (the set
 *               shows both qualified), every other title is the app's alone.
 *   authoring   the viewer is an org admin (`canWrite`) and the org's gallery
 *               holds one template, so "New dashboard" and a template open
 *               their dialogs (the group's adds the app picker).
 */

import { create, type Message } from "@bufbuild/protobuf";

import { DashboardService, DashboardSource, DashboardSummarySchema, type ListDashboardTemplatesResponse } from "@/gen/controlplane/services/dashboard/v1/dashboard_pb";

import type { FixturePack } from "../../transport";
import { groupTweak, type GroupApp } from "../multiApp";

/** A non-shop app's own dashboards, by id: the title it gives each (shop's, when absent). */
const OWN_TITLES: Readonly<Record<string, Readonly<Record<string, string>>>> = {
  billing: { checkout: "Invoice runs", "frontend-web": "Billing portal", "orders-db": "Invoices by state" },
  search: { checkout: "Search funnel", "frontend-web": "Search box", "payments-provider": "Index freshness", "orders-db": "Queries by state" },
};

/** `title` as `app` titles the dashboard `key`. */
function titleIn(app: GroupApp, key: string, title: string): string {
  const own = OWN_TITLES[app.app]?.[key];
  if (own) return own;
  return title.toLowerCase().startsWith("shop:") ? `${app.app}:${title.slice("shop:".length)}` : title;
}

/** A description an app gives a dashboard of its own subject (shop's describes another). */
const OWN_DESCRIPTIONS: Readonly<Record<string, Readonly<Record<string, string>>>> = {
  search: { "payments-provider": "How far the search index lags the catalog, and how long a reindex takes." },
};

/** A description as `app` writes it: its own name where shop's says "shop" (its database, its site). */
const describedIn = (app: GroupApp, description: string, key = "") => OWN_DESCRIPTIONS[app.app]?.[key] ?? description.replace(/\bshop\b/g, app.app);

interface WireSummary {
  ref?: { key: string };
  title: string;
  description: string;
}

groupTweak(
  DashboardService,
  "ListDashboards",
  (app, answer) => {
    for (const d of (answer as unknown as { dashboards: WireSummary[] }).dashboards) {
      d.title = titleIn(app, d.ref?.key ?? "", d.title);
      d.description = describedIn(app, d.description, d.ref?.key);
    }
    return answer;
  },
  (app) => app.app !== "shop"
);

groupTweak(
  DashboardService,
  "GetDashboard",
  (app, answer): Message => {
    const res = answer as unknown as { summary?: WireSummary; spec?: { title?: unknown; description?: unknown } };
    const key = res.summary?.ref?.key ?? "";
    if (res.summary) Object.assign(res.summary, { title: titleIn(app, key, res.summary.title), description: describedIn(app, res.summary.description, key) });
    if (res.spec && typeof res.spec.title === "string") res.spec.title = titleIn(app, key, res.spec.title);
    if (res.spec && typeof res.spec.description === "string") res.spec.description = describedIn(app, res.spec.description, key);
    return answer;
  },
  (app) => app.app !== "shop"
);

groupTweak(DashboardService, "ListDashboards", (_app, answer) => Object.assign(answer, { canWrite: true }));

/** The org's gallery: one template (an org-wide read; shop's answer, the set's merge keeps it once). */
groupTweak(
  DashboardService,
  "ListDashboardTemplates",
  (_app, answer) => {
    (answer as ListDashboardTemplatesResponse).templates = [
      create(DashboardSummarySchema, {
        ref: { source: DashboardSource.TEMPLATE, projectId: "", key: "rpc-latency" },
        source: DashboardSource.TEMPLATE,
        title: "RPC latency",
        description: "p50, p95 and p99 of every RPC, with its error rate",
        readOnly: true,
        panelCount: 6,
        category: "service",
      }),
    ];
    return answer;
  },
  (app) => app.app === "shop"
);

export function overlays(_opts: { split: boolean }): FixturePack[] {
  return [];
}
