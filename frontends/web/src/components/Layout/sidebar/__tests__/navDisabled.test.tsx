// Copyright (c) 2026 Reliant Labs

/**
 * A nav config's `disabled` (navConfig/types.ts DISABLED): the items a host
 * draws but cannot serve, named by id or by the console page a row opens,
 * are drawn where they are from their own label and icon, inert — no link,
 * no click, out of the tab order, `aria-disabled` with the reason as the
 * tooltip, never current — for a row, an area (no drill-in), a group (it
 * never opens) and a slot (its label and icon, not its widget). A config
 * without `disabled` draws exactly as before.
 */

import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { consolePageOf, consolePath, orgPageOf } from "../../../Forge/Console/paths";
import { activeArea, disabledReason, hrefOf, hybridNav, type NavConfig, type NavCtx, type NavGroup, type NavItem, type NavRow } from "../navConfig";
import { NavRenderer } from "../NavRenderer";

vi.mock("@/lib/changesFeature", () => ({ changesUIEnabled: () => false }));

const REASON = "Not available here";

function ctxAt(pathname: string): NavCtx {
  return {
    pathname,
    search: {},
    mode: "one",
    projectId: "p1",
    projectName: "shopfront",
    app: "shopfront",
    console: null,
    page: consolePageOf(pathname)?.page ?? null,
    orgPage: orgPageOf(pathname),
  };
}

const icon = <svg data-testid="icon" />;
const row = (id: string, over: Partial<NavRow> = {}): NavRow => ({ kind: "row", id, label: `Row ${id}`, icon, href: () => `/${id}`, match: (ctx) => ctx.pathname === `/${id}`, ...over });

/** One of each kind, in the nav and the footer. */
const items: readonly NavItem[] = [
  row("plain"),
  row("billing", { badge: () => ({ type: "count", value: 3 }), trail: "workflows-pill" }),
  row("usage", { page: "usage" }),
  { kind: "area", id: "perf", label: "Perf", icon, match: (ctx) => ctx.pathname.startsWith("/perf"), children: [row("perf-a")] },
  { kind: "group", id: "money", label: "Money", icon, children: [row("money-a")] },
  { kind: "slot", id: "slot-help", slot: "help", label: "Help", icon },
  { kind: "slot", id: "slot-inbox", slot: "inbox" },
];
const footer: readonly NavItem[] = [row("settings", { action: "update-button" }), { kind: "slot", id: "slot-help-footer", slot: "help", label: "Help", icon }];

const base: NavConfig = { items, footer };
const disabled: NavConfig = {
  items,
  footer,
  disabled: { ids: ["billing", "perf", "money", "slot-help", "slot-inbox", "settings", "slot-help-footer"], pages: ["usage"], reason: REASON },
};

const slots = {
  help: () => <button data-testid="help-widget">Help</button>,
  inbox: () => <a data-testid="inbox-widget" href="/inbox">Inbox</a>,
  "workflows-pill": () => <span data-testid="pill">pill</span>,
  "update-button": () => <button data-testid="update">Update</button>,
};

function draw(config: NavConfig, pathname = "/plain") {
  const onNavigate = vi.fn();
  const view = render(<NavRenderer config={config} ctx={ctxAt(pathname)} slots={slots} onNavigate={onNavigate} />);
  return { onNavigate, ...view };
}

function expectInert(el: HTMLElement, onNavigate: ReturnType<typeof vi.fn>) {
  expect(el).toHaveAttribute("aria-disabled", "true");
  expect(el).toHaveAttribute("title", REASON);
  expect(el).toHaveAttribute("data-disabled");
  expect(el).not.toHaveAttribute("href");
  expect(el).not.toHaveAttribute("tabindex");
  expect(el).not.toHaveAttribute("aria-current");
  expect(el.tagName).not.toBe("A");
  expect(el.tagName).not.toBe("BUTTON");
  expect(el.className).toContain("text-muted-foreground");
  expect(el.className).toContain("cursor-not-allowed");
  expect(el.className).not.toContain("hover:bg");
  fireEvent.click(el);
  expect(onNavigate).not.toHaveBeenCalled();
}

describe("a config's disabled items", () => {
  it("are named by id, or a row by the page it opens; nothing without `disabled`", () => {
    expect(disabledReason(items[1], disabled)).toBe(REASON);
    expect(disabledReason(items[2], disabled)).toBe(REASON);
    expect(disabledReason(items[0], disabled)).toBeUndefined();
    for (const item of [...items, ...footer]) expect(disabledReason(item, base), item.id).toBeUndefined();
  });

  it("draws a disabled row from its label and icon, inert, with no trail, badge or action", () => {
    const { onNavigate } = draw(disabled);
    const billing = screen.getByTestId("nav-billing");
    expect(billing).toHaveTextContent("Row billing");
    expect(billing.querySelector("[data-testid='icon']")).not.toBeNull();
    expect(billing).not.toHaveTextContent("3");
    expect(screen.queryByTestId("pill")).toBeNull();
    expectInert(billing, onNavigate);
    // By page, too.
    expectInert(screen.getByTestId("nav-usage"), onNavigate);
    // A footer row: no action (Settings' update button).
    expectInert(screen.getByTestId("nav-settings"), onNavigate);
    expect(screen.queryByTestId("update")).toBeNull();
    // The rest work.
    expect(screen.getByTestId("nav-plain")).toHaveAttribute("href", "/plain");
  });

  it("is never current, even on its own page", () => {
    draw(disabled, "/billing");
    expect(screen.getByTestId("nav-billing")).not.toHaveAttribute("aria-current");
  });

  it("draws a disabled area as its row with ›, and never drills in, even on its routes", () => {
    const { onNavigate } = draw(disabled, "/perf/x");
    expect(activeArea(disabled, ctxAt("/perf/x"))).toBeNull();
    expect(activeArea(base, ctxAt("/perf/x"))?.id).toBe("perf");
    expect(screen.queryByTestId("nav-drill-in")).toBeNull();
    const perf = screen.getByTestId("nav-perf");
    expect(perf.querySelector("svg.lucide-chevron-right")).not.toBeNull();
    expectInert(perf, onNavigate);
    expect(screen.queryByTestId("nav-perf-a")).toBeNull();
  });

  it("draws a disabled group's header closed, and clicking it does not open it", () => {
    const { onNavigate } = draw(disabled);
    const money = screen.getByTestId("nav-money");
    expect(screen.getByTestId("nav-money-group")).toContainElement(money);
    expect(money).toHaveAttribute("role", "button");
    expect(money).toHaveAttribute("aria-expanded", "false");
    expectInert(money, onNavigate);
    expect(screen.queryByTestId("nav-money-a")).toBeNull();
  });

  it("draws a disabled slot's label and icon instead of its widget, and nothing for a slot without a label", () => {
    const { onNavigate } = draw(disabled);
    expect(screen.queryByTestId("help-widget")).toBeNull();
    const help = screen.getByTestId("nav-slot-help");
    expect(help).toHaveTextContent("Help");
    expect(help.querySelector("[data-testid='icon']")).not.toBeNull();
    expectInert(help, onNavigate);
    expectInert(screen.getByTestId("nav-slot-help-footer"), onNavigate);
    expect(screen.queryByTestId("inbox-widget")).toBeNull();
    expect(screen.queryByTestId("nav-slot-inbox")).toBeNull();
  });

  it("changes nothing in a config without `disabled`", () => {
    const { container: plain } = draw(base);
    const before = plain.innerHTML;
    expect(plain.querySelector("[aria-disabled], [data-disabled]")).toBeNull();
    expect(screen.getAllByTestId("help-widget")).toHaveLength(2);
    expect(screen.getByTestId("inbox-widget")).toBeInTheDocument();
    expect(screen.getByTestId("update")).toBeInTheDocument();
    expect(screen.getByTestId("nav-billing")).toHaveAttribute("href", "/billing");
    // A disabled set that names nothing draws the same.
    const { container: same } = draw({ ...base, disabled: { ids: [], reason: REASON } });
    expect(same.innerHTML).toBe(before);
  });

  it("changes nothing in the app's nav: it disables nothing", () => {
    expect(hybridNav.disabled).toBeUndefined();
    const { container } = render(<NavRenderer config={hybridNav} ctx={ctxAt(consolePath("shopfront", { kind: "overview" }))} slots={{}} onNavigate={vi.fn()} />);
    expect(container.querySelector("[aria-disabled], [data-disabled]")).toBeNull();
  });
});

describe("a row's page", () => {
  /** Every row of a config, in every group and area, at `ctx`. */
  // Rows, and the groups with a page of their own (Services, Observability), which name it too.
  const rowsOf = (list: readonly NavItem[], ctx: NavCtx): (NavRow | NavGroup)[] =>
    list.flatMap((item): (NavRow | NavGroup)[] =>
      item.kind === "row"
        ? [item]
        : item.kind === "group" || item.kind === "area"
          ? [...(item.kind === "group" ? [item] : []), ...rowsOf(typeof item.children === "function" ? item.children(ctx) : item.children, ctx)]
          : [],
    );

  it("is the kind of console page the row opens (what `disabled.pages` names)", () => {
    const ctx = ctxAt(consolePath("shopfront", { kind: "overview" }));
    const tagged = rowsOf([...hybridNav.items, ...hybridNav.footer], ctx).filter((item) => item.page);
    expect(tagged.map((item) => item.id)).toEqual(expect.arrayContaining(["services", "observability", "project-usage", "site-insights", "previews", "auth"]));
    for (const item of tagged) {
      const href = hrefOf(item, ctx)!;
      expect(consolePageOf(href.split("?")[0])?.page.kind, item.id).toBe(item.page);
    }
  });
});
