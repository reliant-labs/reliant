// Copyright (c) 2026 Reliant Labs

/**
 * demoNav == hybridNav + DEMO_OWN_ITEMS: the public demo draws the app's own
 * nav (Forge/Demo/demoNavConfig.ts), the same item objects in the same order,
 * with only the demo's own (Home, How it was built, its phone actions) added.
 * Only GTM is intentionally left out: what the demo cannot serve is named in
 * its `disabled` (the account's rows by id, DEMO_DISABLED_IDS; the pages it
 * does not serve, DEMO_HIDDEN_PAGES) and drawn grayed out. An item the app
 * adds, moves, renames or regroups arrives in the demo too, or this fails.
 */

import { describe, expect, it, vi } from "vitest";

import { consolePageOf, consolePath, orgPageOf } from "../../Console/paths";
import { disabledReason, flattenIds, hybridNav, visibleItems, childrenOf, type NavConfig, type NavCtx, type NavItem } from "@/components/Layout/sidebar/navConfig";
import { DEMO_HIDDEN_PAGES, DEMO_UNAVAILABLE, FORGE_DEMO_PATH } from "../demoPath";
import { DEMO_DISABLED_IDS, DEMO_OWN_ITEMS, demoActionsSlot, demoBuiltRow, demoHomeRow, demoNav } from "../demoNavConfig";
import { changesUIEnabled as demoChangesUIEnabled } from "@/lib/changesFeature.demo";

// The app's CHANGES_UI, off unless a test turns it on: the demo bundle's twin (lib/changesFeature.demo.ts) is on.
const changesUI = vi.hoisted(() => ({ on: false }));
vi.mock("@/lib/changesFeature", () => ({ changesUIEnabled: () => changesUI.on }));

const APP = "shop";

function ctxAt(href: string): NavCtx {
  const [pathname, query = ""] = href.split("?");
  return {
    pathname,
    search: Object.fromEntries(new URLSearchParams(query)),
    mode: "one",
    projectId: "p1",
    projectName: APP,
    app: APP,
    console: null,
    page: consolePageOf(pathname)?.page ?? null,
    orgPage: orgPageOf(pathname),
  };
}

const PLACES = [
  consolePath(APP, { kind: "overview" }),
  consolePath(APP, { kind: "obs-view", view: "traces" }),
  consolePath(APP, { kind: "secrets" }),
  "/project/p1",
  "/inbox",
  `${FORGE_DEMO_PATH}?section=home`,
];

const own = new Set(DEMO_OWN_ITEMS.map((item) => item.id));

/** Every item a config draws for `ctx`, depth first, as id → label. */
function drawn(items: readonly NavItem[], ctx: NavCtx): { id: string; label: string | undefined }[] {
  return visibleItems(items, ctx).flatMap((item) => [
    { id: item.id, label: "label" in item ? item.label : undefined },
    ...drawn(childrenOf(item, ctx), ctx),
  ]);
}

describe("demoNav", () => {
  for (const part of ["items", "footer"] as const) {
    it(`${part}: is hybridNav's list except GTM, the same objects in the same order, with only the demo's own added`, () => {
      // GTM is intentionally omitted; every other item the app adds must arrive in the demo too.
      const app = hybridNav[part].filter((item) => item.id !== "gtm");
      const demo = demoNav[part].filter((item) => !own.has(item.id));
      expect(demo.map((item) => item.id)).toEqual(app.map((item) => item.id));
      demo.forEach((item, i) => expect(item, item.id).toBe(app[i]));
    });
  }

  it("puts the demo's own items where it says: Home first, the phone's actions then How it was built atop the footer", () => {
    expect(demoNav.items[0]).toBe(demoHomeRow);
    expect(demoNav.footer[0]).toBe(demoActionsSlot);
    expect(demoNav.footer[1]).toBe(demoBuiltRow);
    expect(DEMO_OWN_ITEMS.every((item) => [...demoNav.items, ...demoNav.footer].includes(item))).toBe(true);
  });

  it("disables the account's items by id, every one an item the app's nav has, and the pages it does not serve", () => {
    expect(demoNav.disabled).toEqual({ ids: DEMO_DISABLED_IDS, pages: DEMO_HIDDEN_PAGES, reason: DEMO_UNAVAILABLE });
    expect(DEMO_UNAVAILABLE).toBe("Not available in the demo");
    const appTop = new Map([...hybridNav.items, ...hybridNav.footer].map((item) => [item.id, item]));
    for (const id of DEMO_DISABLED_IDS) {
      expect(appTop.has(id), id).toBe(true);
      expect(disabledReason(appTop.get(id)!, demoNav), id).toBe(DEMO_UNAVAILABLE);
      // The app's own config disables nothing.
      expect(disabledReason(appTop.get(id)!, hybridNav), id).toBeUndefined();
    }
    expect(hybridNav.disabled).toBeUndefined();
  });

  it("still draws every item it disables, where the app draws it", () => {
    for (const place of PLACES) {
      const ctx = ctxAt(place);
      const ids = [...drawn(demoNav.items, ctx), ...drawn(demoNav.footer, ctx)].map((item) => item.id);
      for (const id of DEMO_DISABLED_IDS) expect(ids, `${id} at ${place}`).toContain(id);
    }
  });

  it("draws every item the app draws, everywhere, with no Settings sections", () => {
    for (const place of PLACES) {
      const ctx = ctxAt(place);
      for (const part of ["items", "footer"] as const) {
        expect(drawn(demoNav[part], ctx).filter((item) => !own.has(item.id))).toEqual(drawn(hybridNav[part], ctx));
      }
    }
    expect(demoNav.sectionPages).toBeUndefined();
  });

  it("draws the app's Inbox and Agents, and its console rows, with the app's labels", () => {
    const ctx = ctxAt(consolePath(APP, { kind: "overview" }));
    const ids = [...flattenIds(demoNav.items, ctx), ...flattenIds(demoNav.footer, ctx)];
    for (const id of ["overview", "slot-inbox", "agents", "dashboards", "observability", "analytics", "deployments", "tests", "data", "storage", "auth", "configure"]) {
      expect(ids).toContain(id);
    }
    const labels = new Map(drawn(hybridNav.items, ctx).map((item) => [item.id, item.label]));
    for (const item of drawn(demoNav.items, ctx).filter((entry) => !own.has(entry.id))) expect(item.label, item.id).toBe(labels.get(item.id));
  });

  it("drills into Agents with the app's own rows: New chat, Inbox, Workflows, Sandboxes, Connectors, the chat list", () => {
    const ctx = ctxAt("/project/p1");
    const agents = demoNav.items.find((item) => item.id === "agents");
    const app = hybridNav.items.find((item) => item.id === "agents");
    expect(agents).toBeDefined();
    expect(childrenOf(agents!, ctx).map((item) => item.id)).toEqual(childrenOf(app!, ctx).map((item) => item.id));
  });

  it("lists Experiments under Analytics in the demo bundle, as the app does with CHANGES_UI on", () => {
    // The demo's twin says the demo serves Forge Changes; the app's flag is the deployment's.
    expect(demoChangesUIEnabled()).toBe(true);
    changesUI.on = true;
    try {
      const ctx = ctxAt(consolePath(APP, { kind: "overview" }));
      expect(flattenIds(demoNav.items, ctx)).toContain("experiments");
    } finally {
      changesUI.on = false;
    }
  });

  it("leaves GTM out, even where its gate would say yes", () => {
    // GTM is not in the public demo until the owner enables it. Its own gate
    // (ctx.features.gtm, GetGtmAccess) is not enough: the demo's fixtures may
    // answer GetGtmAccess as enabled. The app's nav does draw it.
    const ctx: NavCtx = { ...ctxAt(consolePath(APP, { kind: "overview" })), features: { gtm: true } };
    expect([...flattenIds(demoNav.items, ctx), ...flattenIds(demoNav.footer, ctx)]).not.toContain("gtm");
    expect(flattenIds(hybridNav.items, ctx)).toContain("gtm");
  });

  it("draws a row for a page the demo does not serve, disabled", () => {
    const rows: NavItem[] = [];
    const walk = (items: readonly NavItem[], ctx: NavCtx) =>
      visibleItems(items, ctx).forEach((item) => {
        rows.push(item);
        walk(childrenOf(item, ctx), ctx);
      });
    for (const place of PLACES) walk([...demoNav.items, ...demoNav.footer], ctxAt(place));
    const hidden = rows.filter((item) => item.kind === "row" && item.page && DEMO_HIDDEN_PAGES.includes(item.page));
    expect(hidden.map((item) => item.id)).toContain("project-usage");
    for (const item of hidden) expect(disabledReason(item, demoNav), item.id).toBe(DEMO_UNAVAILABLE);
    // Every other console row works.
    const served = rows.filter((item) => item.kind === "row" && item.page && !DEMO_HIDDEN_PAGES.includes(item.page));
    expect(served.length).toBeGreaterThan(0);
    for (const item of served) expect(disabledReason(item, demoNav), item.id).toBeUndefined();
  });

  it("lights Home and How it was built on their own pages, and no console row there", () => {
    const at = (section: string) => ctxAt(`${FORGE_DEMO_PATH}?section=${section}`);
    const config: NavConfig = demoNav;
    const home = config.items.find((item) => item.id === "demo-home");
    const built = config.footer.find((item) => item.id === "demo-built");
    expect(home?.kind === "row" && home.match?.(at("home"))).toBe(true);
    expect(home?.kind === "row" && home.match?.(at("built"))).toBe(false);
    expect(built?.kind === "row" && built.match?.(at("built"))).toBe(true);
    const overview = config.items.find((item) => item.id === "overview");
    expect(overview?.kind === "row" && overview.match?.(at("home"))).toBe(false);
  });
});
