// Copyright (c) 2026 Reliant Labs

/**
 * The owner's nav (U6d; U17's eight console groups): its top-level order,
 * that only Agents, ML and GTM drill in (route-derived, Back restores the top
 * level) and Observability opens in place, a group with a page of its own
 * has a link label and a chevron toggle, Security holds Secrets and Activity,
 * Settings is a plain link whose pages show their own sections, accordions
 * collapse on a second click, Dashboards and Inbox appear once, and a stale
 * `?nav=` changes nothing. GTM › is drawn only when the server says the org
 * may see it (Gtm/shared/access.ts).
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { setTransport } from "@/lib/connect";
import { mockTransport, type MockHandlers } from "@/lib/test-utils";

import { gtmApprovalsPath, gtmLibraryPath, gtmPath, inboxPath, machineSettingsPath, newChatPath, projectChatsPath, runsPath, sandboxesPath, settingsPath } from "@/lib/paths";

import { getReachableSettingsSectionIds, SETTINGS_SECTIONS_WITH_OTHER_NAV_HOME } from "../../../Settings/SettingsNavigation";

import { registerConsoleNavEntry } from "../../../Forge/Console/consoleNavRegistry";
import { consolePageOf, consolePath, obsOverviewPath, orgPageOf, orgPath } from "../../../Forge/Console/paths";
import { activeArea, backHref, childrenOf, drillInIds, flattenIds, hrefOf, hybridNav, isCurrent, visibleItems, type NavArea, type NavCtx } from "../navConfig";
import { NavRenderer } from "../NavRenderer";
import { ShellNavBody } from "../ShellNavBody";
import type { ShellProject } from "../shellProject";

const changesUI = vi.hoisted(() => ({ on: false }));
vi.mock("@/lib/changesFeature", () => ({ changesUIEnabled: () => changesUI.on }));
const runbooksUI = vi.hoisted(() => ({ on: false }));
vi.mock("@/lib/runbooksFeature", () => ({ runbooksUIEnabled: () => runbooksUI.on }));
const adminActionsUI = vi.hoisted(() => ({ on: false }));
vi.mock("@/lib/adminActionsFeature", () => ({ adminActionsUIEnabled: () => adminActionsUI.on }));

// The tab's org, as GetGtmAccess names it.
vi.mock("@/lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/orgScope")>()),
  useOrgScope: () => ({ ready: true, orgId: "org-1", error: null, retry: () => {} }),
}));

function ctxAt(href: string, over: Partial<NavCtx> = {}): NavCtx {
  const [pathname, query = ""] = href.split("?");
  return {
    pathname,
    search: Object.fromEntries(new URLSearchParams(query)),
    mode: "one",
    projectId: "p1",
    projectName: "shopfront",
    app: "shopfront",
    console: null,
    page: consolePageOf(pathname)?.page ?? null,
    orgPage: orgPageOf(pathname),
    ...over,
  };
}

const topIds = (ctx = ctxAt(inboxPath())) => visibleItems(hybridNav.items, ctx).map((item) => item.id);
const renderAt = (href: string, onNavigate = vi.fn()) => render(<NavRenderer config={hybridNav} ctx={ctxAt(href)} slots={{}} onNavigate={onNavigate} />);

describe("the hybrid nav's shape", () => {
  const item = (id: string) => hybridNav.items.find((candidate) => candidate.id === id)!;

  it("has the owner's top-level order (U17: eight console groups)", () => {
    expect(topIds()).toEqual(["overview", "slot-inbox", "agents", "services", "observability", "tests", "data", "insights", "security", "configure"]);
  });

  it("lists Admin actions last in Data ▾ behind ADMIN_ACTIONS_UI, and always on its own pages", () => {
    const actions = consolePath("shopfront", { kind: "admin-actions" });
    const one = consolePath("shopfront", { kind: "admin-action", procedure: "/orders.v1.OrderService/RefundOrder" });
    expect(flattenIds([item("data")], ctxAt(inboxPath()))).not.toContain("admin-actions");
    // Opened from a link with the flag off, it is still where you are.
    expect(flattenIds([item("data")], ctxAt(one))).toContain("admin-actions");
    adminActionsUI.on = true;
    try {
      const ctx = ctxAt(inboxPath());
      expect(flattenIds([item("data")], ctx)).toEqual(["data", "databases", "storage", "auth", "admin-actions"]);
      const row = childrenOf(item("data"), ctx).find((child) => child.id === "admin-actions")!;
      expect(hrefOf(row, ctx)).toBe(actions);
      expect(isCurrent(row, ctxAt(one))).toBe(true);
      expect(isCurrent(row, ctxAt(`${actions}?view=runs`))).toBe(true);
      // No app, no row.
      expect(flattenIds([item("data")], ctxAt(inboxPath(), { app: null }))).not.toContain("admin-actions");
    } finally {
      adminActionsUI.on = false;
    }
  });

  it("puts Tests right after Observability", () => {
    const ids = topIds();
    expect(ids.indexOf("tests")).toBe(ids.indexOf("observability") + 1);
  });

  it("has Usage & billing, Help and Settings in the footer, and no footer Inbox", () => {
    expect(hybridNav.footer.map((item) => item.id)).toEqual(["usage-billing", "slot-help", "settings"]);
    expect(hybridNav.footer.find((item) => item.id === "settings")?.kind).toBe("row");
  });

  it("drills in only for Agents, ML (inside Insights) and GTM", () => {
    expect(drillInIds(hybridNav, ctxAt(inboxPath(), { features: { gtm: true } }))).toEqual(["agents", "ml", "gtm"]);
  });

  it("lists Dashboards once, and Inbox once at the top level and once in Agents", () => {
    const ctx = ctxAt(inboxPath());
    const ids = [...flattenIds(hybridNav.items, ctx), ...flattenIds(hybridNav.footer, ctx)];
    expect(ids.filter((id) => id === "dashboards")).toHaveLength(1);
    expect(ids.filter((id) => id === "slot-inbox")).toHaveLength(1);
    expect(ids.filter((id) => id === "slot-agents-inbox")).toHaveLength(1);
    // Ids stay unique within the config, the two Inbox rows included.
    expect(new Set(ids).size).toBe(ids.length);
  });

  it("makes Configure Domains and Usage, Secrets and Activity having moved to Security", () => {
    expect(flattenIds([item("configure")], ctxAt(inboxPath()))).toEqual(["configure", "domains", "project-usage"]);
  });

  it("groups Databases, Storage and Auth under Data", () => {
    const ctx = ctxAt(inboxPath());
    expect(flattenIds([item("data")], ctx)).toEqual(["data", "databases", "storage", "auth"]);
    const databases = childrenOf(item("data"), ctx)[0];
    expect(databases.kind === "row" && databases.label).toBe("Databases");
    expect(hrefOf(databases, ctx)).toBe(consolePath("shopfront", { kind: "data" }));
  });

  it("makes Services a group whose label opens the Services list, Releases, Environments and Previews beneath it", () => {
    const ctx = ctxAt(inboxPath());
    const services = item("services");
    expect(services.kind).toBe("group");
    expect(hrefOf(services, ctx)).toBe(consolePath("shopfront", { kind: "services" }));
    expect(flattenIds([services], ctx)).toEqual(["services", "releases", "environments", "previews"]);
    const previews = childrenOf(services, ctx).find((item) => item.id === "previews")!;
    expect(hrefOf(previews, ctx)).toBe(`${consolePath("shopfront", { kind: "environments" })}?show=previews`);
    // The previews view lights Previews, not Environments.
    const onPreviews = ctxAt(`${consolePath("shopfront", { kind: "environments" })}?show=previews`);
    expect(isCurrent(previews, onPreviews)).toBe(true);
    expect(isCurrent(childrenOf(services, onPreviews).find((item) => item.id === "environments")!, onPreviews)).toBe(false);
  });

  it.each([
    consolePath("shopfront", { kind: "services" }),
    consolePath("shopfront", { kind: "service", name: "api" }),
    `${consolePath("shopfront", { kind: "services" })}?view=charts`,
  ])("opens Services and lights its label on %s", (href) => {
    renderAt(href);
    expect(screen.getByTestId("nav-services-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-services")).toHaveAttribute("aria-current", "page");
  });

  it("makes Observability Dashboards, Logs, Traces, Errors, Alerts, then a More views fold, its label opening its Overview", () => {
    const ctx = ctxAt(inboxPath());
    const observability = item("observability");
    expect(observability.kind).toBe("group");
    expect(flattenIds([observability], ctx)).toEqual([
      "observability",
      "dashboards",
      "obs-logs",
      "obs-traces",
      "obs-errors",
      "obs-alerts",
      "obs-more",
      "obs-metrics",
      "obs-graph",
      "obs-rpc",
      "obs-profiles",
      "obs-ai",
      "obs-review",
    ]);
    expect(hrefOf(observability, ctx)).toBe(`${obsOverviewPath("shopfront")}`);
  });

  it("makes Insights Product analytics, Experiments, ML ›, Sessions and Site insights, every URL as it was", () => {
    changesUI.on = true;
    try {
      const ctx = ctxAt(inboxPath());
      const insights = item("insights");
      const rows = childrenOf(insights, ctx);
      expect(rows.map((row) => row.id)).toEqual(["analytics", "experiments", "ml", "obs-sessions", "site-insights"]);
      expect(rows.find((row) => row.id === "ml")?.kind).toBe("area");
      expect(rows.map((row) => hrefOf(row, ctx))).toEqual([
        consolePath("shopfront", { kind: "analytics" }),
        consolePath("shopfront", { kind: "experiments" }),
        orgPath({ kind: "ml", view: "overview" }),
        consolePath("shopfront", { kind: "obs-view", view: "sessions" }),
        consolePath("shopfront", { kind: "site-insights" }),
      ]);
      // The five Analytics tabs are the page's own now: one row, lit on each.
      const analytics = rows[0];
      for (const href of [consolePath("shopfront", { kind: "analytics", tab: "users" }), consolePath("shopfront", { kind: "events" })]) {
        expect(isCurrent(analytics, ctxAt(href)), href).toBe(true);
      }
    } finally {
      changesUI.on = false;
    }
  });

  it("gives Agents a Connectors row", () => {
    const ids = flattenIds(hybridNav.items, ctxAt(inboxPath()));
    expect(ids).toEqual(expect.arrayContaining(["connectors", "sandboxes", "workflows-runs", "workflows-library", "slot-chat-list", "slot-new-chat"]));
    // AI providers lives in Settings only (U6e).
    expect(ids).not.toContain("ai-providers");
  });

  it("lists Experiments under Insights behind CHANGES_UI, and always on its own pages", () => {
    const insights = item("insights");
    const experiments = consolePath("shopfront", { kind: "experiments" });
    expect(flattenIds([insights], ctxAt(inboxPath()))).not.toContain("experiments");
    // Opened by its URL with the flag off, it is still where you are.
    const onPage = ctxAt(experiments);
    expect(flattenIds([insights], onPage)).toContain("experiments");
    expect(activeArea(hybridNav, onPage)).toBe(null);
    changesUI.on = true;
    try {
      const ctx = ctxAt(inboxPath());
      const row = childrenOf(insights, ctx).find((item) => item.id === "experiments")!;
      expect(hrefOf(row, ctx)).toBe(experiments);
      // Forge Changes is out of beta: neither the row nor Insights carries a badge.
      expect(row.kind === "row" && row.badge?.(ctx)).toBeFalsy();
      expect(insights.kind === "group" && insights.badge).toBeFalsy();
      expect(isCurrent(row, ctxAt(consolePath("shopfront", { kind: "experiment", changeId: "c-1" })))).toBe(true);
    } finally {
      changesUI.on = false;
    }
  });

  it("lists Runbooks after Alerts behind RUNBOOKS_UI, and always on its own pages", () => {
    const observability = item("observability");
    const runbooks = consolePath("shopfront", { kind: "runbooks" });
    expect(flattenIds([observability], ctxAt(inboxPath()))).not.toContain("obs-runbooks");
    // Opened by an alert's runbook_url with the flag off, it is still where you are, inside Observability.
    const onPage = ctxAt(`${runbooks}?alert=error-rate&env=prod`);
    expect(flattenIds([observability], onPage)).toContain("obs-runbooks");
    expect(isCurrent(observability, onPage)).toBe(true);
    runbooksUI.on = true;
    try {
      const ctx = ctxAt(inboxPath());
      const ids = flattenIds([observability], ctx);
      expect(ids.slice(ids.indexOf("obs-alerts"), ids.indexOf("obs-alerts") + 2)).toEqual(["obs-alerts", "obs-runbooks"]);
      const row = childrenOf(observability, ctx).find((item) => item.id === "obs-runbooks")!;
      expect(hrefOf(row, ctx)).toBe(runbooks);
      expect(isCurrent(row, ctxAt(consolePath("shopfront", { kind: "runbook", name: "alerts/error-rate" })))).toBe(true);
    } finally {
      runbooksUI.on = false;
    }
  });

  it("keeps the same top level across several projects", () => {
    expect(topIds(ctxAt(inboxPath(), { mode: "all", projectId: null }))).toEqual(topIds());
  });
});

describe("Security, Secrets and Activity (U17, owner)", () => {
  const security = () => hybridNav.items.find((item) => item.id === "security")!;
  const activityHref = consolePath("shopfront", { kind: "activity" });

  it("puts Security at the top level with Secrets, then Activity last, after the rows registered into it", () => {
    const console = { project: "shopfront", page: { kind: "secrets" as const }, env: "prod", envs: [] };
    const ctx = ctxAt(consolePath("shopfront", { kind: "secrets" }), { console });
    expect(topIds(ctx)).toContain("security");
    expect(flattenIds([security()], ctx)).toEqual(["security", "secrets", "activity"]);
    const unregister = registerConsoleNavEntry({ id: "advisories", label: "Advisories", segment: "advisories", after: "more-tools", group: "security" });
    try {
      expect(flattenIds([security()], ctx)).toEqual(["security", "registered-advisories", "secrets", "activity"]);
      // Not in Insights: a Security row joins Security alone.
      const insights = hybridNav.items.find((item) => item.id === "insights")!;
      expect(childrenOf(insights, ctx).map((item) => item.id)).not.toContain("registered-advisories");
    } finally {
      unregister();
    }
  });

  it("draws Activity nowhere else: not at the top level, not in Configure", () => {
    const ctx = ctxAt(inboxPath());
    expect(topIds(ctx)).not.toContain("activity");
    const ids = flattenIds(hybridNav.items, ctx);
    expect(ids.filter((id) => id === "activity")).toHaveLength(1);
    expect(ids.filter((id) => id === "secrets")).toHaveLength(1);
  });

  it("labels Activity short, with its full name as the tooltip and accessible name, lit on its page under an open Security", () => {
    renderAt(activityHref);
    expect(screen.getByTestId("nav-security")).toHaveAttribute("aria-expanded", "true");
    const activity = screen.getByRole("link", { name: "Activity (audit log)" });
    expect(activity).toHaveTextContent(/^Activity$/);
    expect(activity).toHaveAttribute("title", "Activity (audit log)");
    expect(activity).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("nav-security-group")).toContainElement(activity);
  });

  it("is two clicks from a console page with Security folded: open Security, then Activity", () => {
    const onNavigate = vi.fn();
    renderAt(consolePath("shopfront", { kind: "releases" }), onNavigate);
    expect(screen.queryByTestId("nav-activity")).toBeNull();
    fireEvent.click(screen.getByTestId("nav-security"));
    fireEvent.click(screen.getByTestId("nav-activity"));
    expect(onNavigate).toHaveBeenCalledTimes(1);
    expect(onNavigate).toHaveBeenLastCalledWith(activityHref);
  });
});

describe("a group with a page of its own: the label is a link, the chevron the fold", () => {
  const servicesHref = consolePath("shopfront", { kind: "services" });

  it("draws the label as a link to the page, and the chevron as a separate button carrying aria-expanded", () => {
    renderAt(inboxPath());
    const label = screen.getByTestId("nav-services");
    const toggle = screen.getByTestId("nav-services-toggle");
    expect(label.tagName).toBe("A");
    expect(label).toHaveAttribute("href", servicesHref);
    expect(label).not.toHaveAttribute("aria-expanded");
    expect(screen.getByRole("link", { name: "Services" })).toBe(label);
    expect(toggle.tagName).toBe("BUTTON");
    expect(toggle).toHaveAttribute("type", "button");
    expect(toggle).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByRole("button", { name: "Services pages" })).toBe(toggle);
    // A group without a page keeps one target: the whole row toggles.
    expect(screen.getByTestId("nav-data").tagName).toBe("BUTTON");
    expect(screen.getByTestId("nav-data")).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("nav-data-toggle")).toBeNull();
  });

  it("opens the page from the label, and folds and unfolds from the chevron without navigating", () => {
    const onNavigate = vi.fn();
    renderAt(inboxPath(), onNavigate);
    const toggle = () => screen.getByTestId("nav-services-toggle");
    fireEvent.click(toggle());
    expect(toggle()).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-releases")).toBeInTheDocument();
    fireEvent.click(toggle());
    expect(toggle()).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("nav-releases")).toBeNull();
    expect(onNavigate).not.toHaveBeenCalled();
    fireEvent.click(screen.getByTestId("nav-services"));
    expect(onNavigate).toHaveBeenCalledWith(servicesHref);
    // A destination, not a drill-in: a drawer closes on it.
    expect(onNavigate.mock.calls[0]).toHaveLength(1);
  });

  it("lights the label on the group's own page only; on a row's page the row is lit and the group open", () => {
    const { unmount } = renderAt(servicesHref);
    expect(screen.getByTestId("nav-services")).toHaveAttribute("aria-current", "page");
    unmount();
    renderAt(consolePath("shopfront", { kind: "releases" }));
    expect(screen.getByTestId("nav-services")).not.toHaveAttribute("aria-current");
    expect(screen.getByTestId("nav-services-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-releases")).toHaveAttribute("aria-current", "page");
  });

  it("folds the current group from its chevron, and the next navigation into it reopens it", () => {
    const onNavigate = vi.fn();
    const { rerender } = renderAt(consolePath("shopfront", { kind: "releases" }), onNavigate);
    fireEvent.click(screen.getByTestId("nav-services-toggle"));
    expect(screen.queryByTestId("nav-releases")).toBeNull();
    rerender(<NavRenderer config={hybridNav} ctx={ctxAt(consolePath("shopfront", { kind: "environments" }))} slots={{}} onNavigate={onNavigate} />);
    expect(screen.getByTestId("nav-services-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-environments")).toHaveAttribute("aria-current", "page");
  });
});

describe("the Inbox, at the top level and in Agents ›", () => {
  const agents = () => hybridNav.items.find((item) => item.id === "agents")!;
  // A stand-in for the shell's Inbox row: it renders whatever the slot is handed, lit on /inbox.
  const inboxSlot = (ctx: NavCtx, onNavigate: (href: string) => void) => ({
    "new-chat": () => <span>New chat</span>,
    inbox: () => (
      <a href={inboxPath()} aria-current={ctx.pathname === inboxPath() ? ("page" as const) : undefined} data-testid="inbox-row" onClick={(e) => (e.preventDefault(), onNavigate(inboxPath()))}>
        Inbox <span data-testid="inbox-row-badge">3</span>
      </a>
    ),
  });
  const renderWithInbox = (href: string, onNavigate = vi.fn()) => {
    const ctx = ctxAt(href);
    render(<NavRenderer config={hybridNav} ctx={ctx} slots={inboxSlot(ctx, onNavigate)} onNavigate={onNavigate} />);
    return onNavigate;
  };

  it("puts Agents' Inbox right under New chat, on the same slot as the top level's", () => {
    const ctx = ctxAt(projectChatsPath("p1"));
    expect(childrenOf(agents(), ctx).map((item) => item.id)).toEqual(["slot-new-chat", "slot-agents-inbox", "slot-phone", "workflows", "sandboxes", "connectors", "slot-chat-list"]);
    const agentsInbox = childrenOf(agents(), ctx).find((item) => item.id === "slot-agents-inbox")!;
    const topInbox = hybridNav.items.find((item) => item.id === "slot-inbox")!;
    expect(agentsInbox.kind === "slot" && agentsInbox.slot).toBe("inbox");
    expect(topInbox.kind === "slot" && topInbox.slot).toBe("inbox");
  });

  it("keeps /inbox on the top level (it is not an Agents route), its top-level row the one drawn and lit", () => {
    expect(activeArea(hybridNav, ctxAt(inboxPath()))).toBeNull();
    expect(isCurrent(agents(), ctxAt(inboxPath()))).toBe(false);
    renderWithInbox(inboxPath());
    expect(screen.getByTestId("nav-top")).toBeInTheDocument();
    expect(screen.getByTestId("nav-slot-inbox")).toBeInTheDocument();
    expect(screen.queryByTestId("nav-slot-agents-inbox")).toBeNull();
    expect(screen.getAllByTestId("inbox-row")).toHaveLength(1);
    expect(screen.getByTestId("inbox-row")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("inbox-row-badge")).toHaveTextContent("3");
  });

  it.each([projectChatsPath("p1"), newChatPath(), runsPath(), sandboxesPath()])("draws Agents' Inbox, with its badge, in the drill-in on %s", (href) => {
    const onNavigate = renderWithInbox(href);
    const drill = screen.getByTestId("nav-drill-in");
    expect(drill).toHaveAttribute("data-area", "agents");
    expect(screen.queryByTestId("nav-slot-inbox")).toBeNull();
    const row = screen.getByTestId("inbox-row");
    expect(screen.getByTestId("nav-slot-agents-inbox")).toContainElement(row);
    expect(row).toHaveAttribute("href", inboxPath());
    expect(row).not.toHaveAttribute("aria-current");
    expect(screen.getByTestId("inbox-row-badge")).toHaveTextContent("3");
    // Under New chat, above Workflows.
    const order = ["nav-slot-new-chat", "nav-slot-agents-inbox", "nav-workflows"].map((id) => screen.getByTestId(id));
    for (let i = 1; i < order.length; i++) expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    fireEvent.click(row);
    expect(onNavigate).toHaveBeenLastCalledWith(inboxPath());
  });
});

describe("drill-in is derived from the route", () => {
  const logs = consolePath("shopfront", { kind: "obs-view", view: "logs" });
  it.each([
    [projectChatsPath("p1"), "agents"],
    [newChatPath(), "agents"],
    [runsPath(), "agents"],
    // Observability opens in place (U17): its pages keep the top level.
    [logs, null],
    [obsOverviewPath("shopfront"), null],
    [consolePath("shopfront", { kind: "site-insights" }), null],
    [orgPath({ kind: "obs-view", view: "traces" }), null],
    [orgPath({ kind: "ml", view: "runs" }), "ml"],
    [consolePath("shopfront", { kind: "analytics" }), null],
    [consolePath("shopfront", { kind: "obs-view", view: "dashboards" }), null],
    [inboxPath(), null],
    [settingsPath("ai"), "settings"],
  ] as const)("%s → %s", (href, area) => {
    expect(activeArea(hybridNav, ctxAt(href))?.id ?? null).toBe(area);
  });

  it("ignores a stale ?nav= in the URL", () => {
    expect(activeArea(hybridNav, ctxAt(`${inboxPath()}?nav=a`))).toBeNull();
    expect(activeArea(hybridNav, ctxAt(`${projectChatsPath("p1")}?nav=b`))?.id).toBe("agents");
  });

  it("drills into ML from inside Insights, and Back lands on the top level", () => {
    const onNavigate = vi.fn();
    const ml = orgPath({ kind: "ml", view: "runs" });
    const { rerender } = renderAt(ml, onNavigate);
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "ml");
    expect(screen.queryByTestId("nav-top")).toBeNull();
    expect(screen.getByTestId("nav-ml-runs")).toHaveAttribute("aria-current", "page");
    fireEvent.click(screen.getByTestId("nav-back"));
    expect(onNavigate).toHaveBeenCalledWith(backHref(ctxAt(ml)), { drill: true });
    rerender(<NavRenderer config={hybridNav} ctx={ctxAt(consolePath("shopfront", { kind: "analytics" }))} slots={{}} onNavigate={onNavigate} />);
    expect(screen.queryByTestId("nav-drill-in")).toBeNull();
    expect(screen.getByTestId("nav-insights")).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(screen.getByTestId("nav-ml"));
    expect(onNavigate).toHaveBeenLastCalledWith(orgPath({ kind: "ml", view: "overview" }), { drill: true });
  });

  it("keeps a drawer open on a drill-in and its back header, not on a destination", () => {
    const onNavigate = vi.fn();
    renderAt(inboxPath(), onNavigate);
    fireEvent.click(screen.getByTestId("nav-agents"));
    expect(onNavigate).toHaveBeenLastCalledWith(projectChatsPath("p1"), { drill: true });
    fireEvent.click(screen.getByTestId("nav-observability"));
    expect(onNavigate).toHaveBeenLastCalledWith(obsOverviewPath("shopfront"));
    fireEvent.click(screen.getByTestId("sidebar-settings-button"));
    expect(onNavigate).toHaveBeenLastCalledWith(settingsPath());
  });
});

describe("Observability, in place", () => {
  const logs = consolePath("shopfront", { kind: "obs-view", view: "logs" });

  it("opens under the top level on its views, the view's row lit and the label not", () => {
    renderAt(logs);
    expect(screen.getByTestId("nav-top")).toBeInTheDocument();
    expect(screen.queryByTestId("nav-drill-in")).toBeNull();
    expect(screen.getByTestId("nav-observability-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-observability")).not.toHaveAttribute("aria-current");
    expect(screen.getByTestId("nav-obs-logs")).toHaveAttribute("aria-current", "page");
    // The fold stays folded until one of its views is the page.
    expect(screen.getByTestId("nav-obs-more")).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("nav-obs-metrics")).toBeNull();
  });

  it("lights its label on its Overview, the app's and the org's", () => {
    const { unmount } = renderAt(obsOverviewPath("shopfront"));
    expect(screen.getByTestId("nav-observability")).toHaveAttribute("aria-current", "page");
    unmount();
    renderAt(orgPath({ kind: "observability" }));
    expect(screen.getByTestId("nav-observability")).toHaveAttribute("aria-current", "page");
  });

  it("opens More views on one of its views", () => {
    renderAt(consolePath("shopfront", { kind: "obs-view", view: "metrics" }));
    expect(screen.getByTestId("nav-obs-more")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-obs-metrics")).toHaveAttribute("aria-current", "page");
  });

  it("carries the firing-alerts count on its own row, folded or open, and on Alerts", () => {
    const console = { project: "shopfront", page: { kind: "overview" as const }, env: "prod", envs: [], alertsFiring: 2 };
    const { unmount } = render(<NavRenderer config={hybridNav} ctx={ctxAt(inboxPath(), { console })} slots={{}} onNavigate={vi.fn()} />);
    expect(screen.getByTestId("nav-observability-toggle")).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByTestId("nav-observability")).toHaveTextContent(/^Observability2 alerts firing$/);
    unmount();
    render(<NavRenderer config={hybridNav} ctx={ctxAt(logs, { console })} slots={{}} onNavigate={vi.fn()} />);
    expect(screen.getByTestId("nav-observability")).toHaveTextContent("2");
    expect(screen.getByTestId("nav-obs-alerts")).toHaveTextContent("2");
  });

  it("lists the app's own dashboards under Dashboards, whose label opens the Dashboards page", () => {
    const customDashboards = [{ dashKind: "repo", key: "checkout", title: "Checkout" }];
    const console = { project: "shopfront", page: { kind: "overview" }, env: "prod", envs: [], customDashboards } as unknown as NavCtx["console"];
    const dashboardsHref = consolePath("shopfront", { kind: "obs-view", view: "dashboards" });
    render(<NavRenderer config={hybridNav} ctx={ctxAt(dashboardsHref, { console })} slots={{}} onNavigate={vi.fn()} />);
    expect(screen.getByTestId("nav-dashboards")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("nav-dashboards")).toHaveAttribute("href", `${dashboardsHref}?env=prod`);
    // On its own page it is open, the app's dashboards beneath it; its chevron folds them.
    expect(screen.getByTestId("nav-dashboards-toggle")).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-dashboard-repo-checkout")).toHaveTextContent("Checkout");
    fireEvent.click(screen.getByTestId("nav-dashboards-toggle"));
    expect(screen.queryByTestId("nav-dashboard-repo-checkout")).toBeNull();
  });
});

describe("Settings", () => {
  it("is a plain link, not a drill-in row", () => {
    const onNavigate = vi.fn();
    renderAt(inboxPath(), onNavigate);
    const settings = screen.getByTestId("sidebar-settings-button");
    expect(settings).toHaveAttribute("href", settingsPath());
    expect(settings).not.toHaveAttribute("aria-expanded");
    fireEvent.click(settings);
    expect(onNavigate).toHaveBeenCalledWith(settingsPath());
  });

  it("shows its sections in the nav column on its pages, and stays lit", () => {
    renderAt(settingsPath("ai"));
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "settings");
    expect(screen.getByTestId("nav-settings-ai")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("sidebar-settings-button")).toHaveAttribute("aria-current", "page");
  });

  // Every Settings section's page shows Settings' sections in the nav, except
  // the ones another area owns, which Settings must then neither light up nor
  // reopen (SETTINGS_SECTIONS_WITH_OTHER_NAV_HOME). A section moved under
  // another area without being listed there fails here: that is how bare
  // /settings came to open Agents › Sandboxes with no way back to Settings.
  it.each(getReachableSettingsSectionIds())("%s's page is Settings', or listed as another area's", (section) => {
    const area = activeArea(hybridNav, ctxAt(settingsPath(section)))?.id ?? null;
    if (SETTINGS_SECTIONS_WITH_OTHER_NAV_HOME.includes(section)) expect(area).not.toBe("settings");
    else expect(area).toBe("settings");
  });

  it.each([sandboxesPath(), machineSettingsPath("d-1")])("leaves %s to Agents › Sandboxes, with Settings unlit", (href) => {
    renderAt(href);
    expect(screen.getByTestId("nav-drill-in")).toHaveAttribute("data-area", "agents");
    expect(screen.getByTestId("nav-sandboxes")).toHaveAttribute("aria-current", "page");
    expect(screen.getByTestId("sidebar-settings-button")).not.toHaveAttribute("aria-current");
  });
});

describe("accordions", () => {
  it("collapse on a second click, the current one too; navigating reopens the group holding the page", () => {
    const onNavigate = vi.fn();
    const ctx = (href: string) => ctxAt(href);
    const { rerender } = render(<NavRenderer config={hybridNav} ctx={ctx(consolePath("shopfront", { kind: "domains" }))} slots={{}} onNavigate={onNavigate} />);
    const configure = () => screen.getByTestId("nav-configure");
    expect(configure()).toHaveAttribute("aria-expanded", "true");
    expect(screen.getByTestId("nav-domains")).toHaveAttribute("aria-current", "page");
    fireEvent.click(configure());
    expect(configure()).toHaveAttribute("aria-expanded", "false");
    expect(screen.queryByTestId("nav-domains")).toBeNull();

    fireEvent.click(screen.getByTestId("nav-data"));
    expect(screen.getByTestId("nav-data")).toHaveAttribute("aria-expanded", "true");
    fireEvent.click(screen.getByTestId("nav-data"));
    expect(screen.getByTestId("nav-data")).toHaveAttribute("aria-expanded", "false");

    rerender(<NavRenderer config={hybridNav} ctx={ctx(consolePath("shopfront", { kind: "usage" }))} slots={{}} onNavigate={onNavigate} />);
    expect(configure()).toHaveAttribute("aria-expanded", "true");
  });
});

describe("the nav's tour anchors", () => {
  it("anchors Overview and the app's section groups by data-tour (one set, for the demo's journey and the sample tour)", () => {
    const href = consolePath("shopfront", { kind: "domains" });
    const console = { project: "shopfront", page: { kind: "domains" as const }, env: "prod", envs: [] };
    const { container, unmount } = render(<NavRenderer config={hybridNav} ctx={ctxAt(href, { console })} slots={{}} onNavigate={vi.fn()} />);
    const anchors = [...container.querySelectorAll("[data-tour]")].map((el) => el.getAttribute("data-tour"));
    for (const id of ["forge-console-nav", "nav-overview", "nav-observability", "nav-services", "nav-tests", "nav-data", "nav-security", "nav-configure"]) {
      expect(anchors, id).toContain(id);
    }
    // A group's anchor holds the group: its row, and its rows while open (Configure, on Domains).
    const configure = container.querySelector("[data-tour='nav-configure']")!;
    expect(configure.querySelector("[data-testid='nav-configure']")).not.toBeNull();
    expect(configure.querySelector("[data-testid='nav-domains']")).not.toBeNull();
    expect(container.querySelector("[data-tour='nav-overview'] [data-testid='sidebar-home-button']")).not.toBeNull();
    expect(container.querySelector("[data-tour='nav-observability'] [data-testid='nav-observability']")).not.toBeNull();
    expect(container.querySelector("[data-tour='nav-services'] [data-testid='nav-services-toggle']")).not.toBeNull();
    unmount();
    // Product analytics' row carries its own, inside Insights, open on its page (the tour's Analytics step).
    const onAnalytics = render(<NavRenderer config={hybridNav} ctx={ctxAt(consolePath("shopfront", { kind: "analytics" }))} slots={{}} onNavigate={vi.fn()} />);
    expect(onAnalytics.container.querySelector("[data-tour='nav-analytics'] [data-testid='nav-analytics']")).not.toBeNull();
  });
});

describe("the Agent sandboxes rows' housekeeping dot", () => {
  const slots = { "sandboxes-housekeeping": () => <span data-testid="housekeeping-slot" /> };

  it("Agents › Sandboxes carries it", () => {
    render(<NavRenderer config={hybridNav} ctx={ctxAt(sandboxesPath())} slots={slots} onNavigate={vi.fn()} />);
    expect(screen.getByTestId("nav-sandboxes")).toContainElement(screen.getByTestId("housekeeping-slot"));
  });

  it("Settings › Agent sandboxes carries it, and no other Settings row does", () => {
    render(<NavRenderer config={hybridNav} ctx={ctxAt(settingsPath("notifications"))} slots={slots} onNavigate={vi.fn()} />);
    expect(screen.getAllByTestId("housekeeping-slot")).toHaveLength(1);
    expect(screen.getByTestId("nav-settings-machines")).toContainElement(screen.getByTestId("housekeeping-slot"));
  });
});

describe("GTM ›, gated per org", () => {
  const on = { features: { gtm: true } };

  it("is hidden unless the org's answer is yes", () => {
    expect(topIds(ctxAt(inboxPath()))).not.toContain("gtm");
    expect(topIds(ctxAt(inboxPath(), { features: {} }))).not.toContain("gtm");
    expect(topIds(ctxAt(inboxPath(), { features: { gtm: false } }))).not.toContain("gtm");
  });

  it("sits below Security, right before Configure, when shown, and drills into its pages", () => {
    const ctx = ctxAt(inboxPath(), on);
    const ids = topIds(ctx);
    expect(ids.indexOf("gtm")).toBe(ids.indexOf("security") + 1);
    expect(ids.indexOf("gtm")).toBe(ids.indexOf("configure") - 1);
    const order = hybridNav.items.map((item) => item.id);
    expect(order.indexOf("gtm")).toBe(order.indexOf("security") + 1);
    const gtm = hybridNav.items.find((item) => item.id === "gtm")!;
    expect(childrenOf(gtm, ctx).map((item) => item.id)).toEqual(["gtm-overview", "gtm-review", "gtm-inbox", "gtm-strategy", "gtm-library", "gtm-campaigns", "gtm-workflows", "gtm-calendar", "gtm-events", "gtm-channels", "gtm-positioning", "gtm-voice", "gtm-signals", "gtm-settings"]);
    const labelOf = (id: string) => {
      const row = childrenOf(gtm, ctx).find((item) => item.id === id);
      return row?.kind === "row" && row.label;
    };
    expect(["gtm-overview", "gtm-inbox", "gtm-strategy", "gtm-library", "gtm-settings"].map(labelOf)).toEqual(["Overview", "Needs response", "Strategies", "Strategy library", "Settings"]);
    expect(hrefOf(gtm, ctx)).toBe(gtmPath());
    expect(hrefOf(childrenOf(gtm, ctx).find((item) => item.id === "gtm-library")!, ctx)).toBe(gtmLibraryPath());
  });

  it("lights one row: Overview only on /gtm itself, and the library rather than Strategies on its view", () => {
    const gtm = hybridNav.items.find((item) => item.id === "gtm")!;
    const lit = (href: string) => childrenOf(gtm, ctxAt(href, on)).filter((item) => isCurrent(item, ctxAt(href, on))).map((item) => item.id);
    expect(lit(gtmPath())).toEqual(["gtm-overview"]);
    expect(lit(gtmPath("strategy"))).toEqual(["gtm-strategy"]);
    expect(lit(gtmLibraryPath())).toEqual(["gtm-library"]);
    expect(lit(gtmPath("settings"))).toEqual(["gtm-settings"]);
    // Approvals lives under Settings, so Settings stays lit there.
    expect(lit(gtmApprovalsPath())).toEqual(["gtm-settings"]);
  });

  it("is the area on its pages", () => {
    expect(activeArea(hybridNav, ctxAt(gtmPath("calendar"), on))?.id).toBe("gtm");
  });

  it("numbers what waits on a person, dots what is only suggested, and adds the rows up on the area", () => {
    const gtm = hybridNav.items.find((item) => item.id === "gtm")! as NavArea;
    const none = { inReview: 0, needsResponse: 0, sendsInDoubt: 0, proposedStrategies: 0, newSignals: 0 };
    const badges = (gtmAttention?: NavCtx["gtmAttention"]) => {
      const ctx = ctxAt(inboxPath(), { ...on, gtmAttention });
      const rows = childrenOf(gtm, ctx).flatMap((item) => (item.kind === "row" && item.badge?.(ctx) ? [[item.id, item.badge(ctx)]] : []));
      return { area: gtm.badge?.(ctx), rows: Object.fromEntries(rows) };
    };
    const waiting = (value: number) => ({ type: "count", value, label: "waiting for you" });
    expect(badges({ inReview: 43, needsResponse: 2, sendsInDoubt: 1, proposedStrategies: 3, newSignals: 5 })).toEqual({
      area: waiting(46),
      rows: {
        "gtm-review": waiting(44),
        "gtm-inbox": waiting(2),
        "gtm-strategy": { type: "dot", label: "Proposed strategies" },
        "gtm-signals": { type: "dot", label: "New signals" },
      },
    });
    expect(badges({ ...none, newSignals: 1 })).toEqual({ area: { type: "dot", label: "New suggestions" }, rows: { "gtm-signals": { type: "dot", label: "New signals" } } });
    expect(badges(none)).toEqual({ area: undefined, rows: {} });
    expect(badges()).toEqual({ area: undefined, rows: {} });
  });

  describe("as the shell's nav asks (ShellNavBody → GetGtmAccess)", () => {
    let client: QueryClient;
    afterEach(() => {
      cleanup();
      client.clear();
    });

    const shell = { mode: "one", ids: ["p1"], key: "p1", name: "shopfront", projectId: "p1", app: null, deployed: false, row: undefined } as unknown as ShellProject;

    function renderNav(handlers: MockHandlers) {
      setTransport(mockTransport(handlers));
      client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
      render(
        <QueryClientProvider client={client}>
          <ShellNavBody config={hybridNav} shell={shell} pathname={inboxPath()} search={{}} slots={{}} onNavigate={vi.fn()} />
        </QueryClientProvider>,
      );
    }

    /** Lets an answered read reach the nav. */
    const settle = () => act(() => new Promise((resolve) => setTimeout(resolve, 0)));

    it("is hidden while the answer loads", async () => {
      const asked = vi.fn();
      renderNav({ "GtmService.GetGtmAccess": (req: unknown) => (asked(req), new Promise(() => {})) });
      await waitFor(() => expect(asked).toHaveBeenCalled());
      expect(screen.queryByText("GTM")).not.toBeInTheDocument();
    });

    it("is hidden when the server says no", async () => {
      const asked = vi.fn();
      renderNav({ "GtmService.GetGtmAccess": (req: unknown) => (asked(req), { enabled: false }) });
      await waitFor(() => expect(asked).toHaveBeenCalled());
      await settle();
      expect(screen.queryByText("GTM")).not.toBeInTheDocument();
    });

    it("is hidden when the read fails", async () => {
      renderNav({ "GtmService.GetGtmAccess": { error: new ConnectError("boom", Code.Unavailable) } });
      await waitFor(() => expect(client.getQueryCache().getAll().some((q) => q.state.status === "error")).toBe(true));
      expect(screen.queryByText("GTM")).not.toBeInTheDocument();
    });

    it("is shown when the server says yes, asked in the tab's org", async () => {
      const asked = vi.fn();
      renderNav({ "GtmService.GetGtmAccess": (req: unknown) => (asked((req as { orgId: string }).orgId), { enabled: true }) });
      expect(await screen.findByText("GTM")).toBeInTheDocument();
      expect(asked).toHaveBeenCalledWith("org-1");
    });

    it("counts what waits once the server says yes, and never asks an org without GTM", async () => {
      const counted = vi.fn();
      const attention = { "GtmService.GetGtmAttention": (req: unknown) => (counted((req as { orgId: string }).orgId), { inReview: 2, needsResponse: 1 }) };
      renderNav({ "GtmService.GetGtmAccess": { response: { enabled: true } }, ...attention });
      await waitFor(() => expect(screen.getByTestId("nav-gtm")).toHaveTextContent("3 waiting for you"));
      expect(counted).toHaveBeenCalledWith("org-1");
      cleanup();
      client.clear();
      counted.mockClear();
      const asked = vi.fn();
      renderNav({ "GtmService.GetGtmAccess": (req: unknown) => (asked(req), { enabled: false }), ...attention });
      await waitFor(() => expect(asked).toHaveBeenCalled());
      await settle();
      expect(counted).not.toHaveBeenCalled();
    });

    it("keeps GTM, without a badge, when the counts cannot be read", async () => {
      renderNav({ "GtmService.GetGtmAccess": { response: { enabled: true } }, "GtmService.GetGtmAttention": { error: new ConnectError("boom", Code.Unavailable) } });
      await waitFor(() => expect(client.getQueryCache().getAll().some((q) => q.state.status === "error")).toBe(true));
      expect(screen.getByTestId("nav-gtm")).toHaveTextContent(/^GTM$/);
    });
  });
});
