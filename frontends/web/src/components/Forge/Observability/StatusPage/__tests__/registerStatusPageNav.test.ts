// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Uptime & Status page: the page's row joins the shell nav's
 * Observability group (before its "More views" fold), links to
 * /forge/p/<app>/observability/status-page with the scope, lights there, and
 * opens Observability with it; the path reads back as the page, and
 * the breadcrumb names it under Observability.
 */

import { afterEach, describe, expect, it } from "vitest";

import { childrenOf, hrefOf, hybridNav, isCurrent, type NavCtx } from "../../../../Layout/sidebar/navConfig";
import { consoleCrumbs } from "../../../Console/consoleCrumbs";
import { consolePageOf, consolePath, orgPageOf, statusPagePath } from "../../../Console/paths";
import { registerStatusPageNav } from "../registerStatusPageNav";

const PAGE = "/forge/p/shopfront/observability/status-page";

function ctxAt(pathname: string): NavCtx {
  const page = consolePageOf(pathname)?.page ?? null;
  return {
    pathname,
    search: {},
    mode: "one",
    projectId: "p1",
    projectName: "shopfront",
    app: "shopfront",
    console: { project: "shopfront", page: page ?? { kind: "overview" }, env: "prod", envs: [] },
    page,
    orgPage: orgPageOf(pathname),
  };
}

const observability = hybridNav.items.find((item) => item.id === "observability")!;
const rowIds = (ctx: NavCtx) => childrenOf(observability, ctx).map((item) => item.id);

let unregister: (() => void) | undefined;
afterEach(() => {
  unregister?.();
  unregister = undefined;
});

describe("the status page's path", () => {
  it("round-trips through consolePath and consolePageOf", () => {
    expect(consolePath("shopfront", { kind: "status-page" })).toBe(PAGE);
    expect(statusPagePath("shopfront")).toBe(PAGE);
    expect(consolePageOf(PAGE)).toEqual({ project: "shopfront", page: { kind: "status-page" } });
    expect(consolePageOf(`${PAGE}/extra`)).toBeNull();
  });

  it("is crumbed under Observability", () => {
    expect(consoleCrumbs("shopfront", { kind: "status-page" }, "prod").map((crumb) => crumb.label)).toEqual(["Observability", "Uptime & Status page"]);
  });
});

describe("Observability › Uptime & Status page", () => {
  it("is not in the nav until the page registers", () => {
    expect(rowIds(ctxAt("/forge/p/shopfront/secrets"))).not.toContain("registered-status-page");
  });

  it("sits in Observability just before its \"More views\" fold, linking to the page with the scope", () => {
    unregister = registerStatusPageNav();
    const ctx = ctxAt("/forge/p/shopfront/secrets");
    const ids = rowIds(ctx);
    expect(ids.slice(-2)).toEqual(["registered-status-page", "obs-more"]);
    const row = childrenOf(observability, ctx).find((item) => item.id === "registered-status-page")!;
    expect(row.kind === "row" ? row.label : null).toBe("Uptime & Status page");
    expect(hrefOf(row, ctx)).toBe(`${PAGE}?env=prod`);
    // It joins Observability alone, not Insights.
    const insights = hybridNav.items.find((item) => item.id === "insights")!;
    expect(childrenOf(insights, ctx).map((item) => item.id)).not.toContain("registered-status-page");
  });

  it("lights on its page, and Observability with it", () => {
    unregister = registerStatusPageNav();
    const ctx = ctxAt(PAGE);
    const row = childrenOf(observability, ctx).find((item) => item.id === "registered-status-page")!;
    expect(isCurrent(row, ctx)).toBe(true);
    expect(isCurrent(observability, ctx)).toBe(true);
    expect(isCurrent(row, ctxAt("/forge/p/shopfront/observability/logs"))).toBe(false);
  });
});
