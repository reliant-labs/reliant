// Copyright (c) 2026 Reliant Labs

/**
 * Security ▾ (U6 follow-up): the Security pages' rows join the shell nav's
 * Security group, Vulnerabilities then SBOMs, linking to #3085's paths and lit
 * on them, before Secrets and Activity (U17); without them the group holds
 * those two alone. forgeConsoleRoutes registers them at load.
 */

import { afterEach, describe, expect, it } from "vitest";

import { activeArea, childrenOf, flattenIds, hrefOf, hybridNav, isCurrent, visibleItems, type NavCtx } from "../../../Layout/sidebar/navConfig";
import { consoleNavEntries } from "../../Console/consoleNavRegistry";
import { consolePageOf, orgPageOf } from "../../Console/paths";
import { registerSecurityNav } from "../registerSecurityNav";

const VULNS = "/forge/p/shopfront/security/vulnerabilities";
const ADVISORY = "/forge/p/shopfront/security/vulnerabilities/GHSA-xxxx-yyyy-zzzz";
const SBOMS = "/forge/p/shopfront/security/sboms";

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

const security = (ctx: NavCtx) => visibleItems(hybridNav.items, ctx).find((item) => item.id === "security");
const rows = (ctx: NavCtx) => childrenOf(security(ctx)!, ctx);

let unregister: (() => void) | undefined;
afterEach(() => {
  unregister?.();
  unregister = undefined;
});

describe("Security ▾", () => {
  it("holds Secrets and Activity alone until the Security rows register", () => {
    const ctx = ctxAt("/forge/p/shopfront/secrets");
    expect(flattenIds(hybridNav.items, ctx)).toContain("security");
    expect(rows(ctx).map((row) => row.id)).toEqual(["secrets", "activity"]);
  });

  it("lists Vulnerabilities then SBOMs, before Secrets and Activity, linking to the Security pages", () => {
    unregister = registerSecurityNav();
    const ctx = ctxAt("/forge/p/shopfront/secrets");
    const top = visibleItems(hybridNav.items, ctx).map((item) => item.id);
    expect(top.indexOf("security")).toBe(top.indexOf("configure") - 1);
    expect(rows(ctx).map((row) => [row.id, row.kind === "row" ? row.label : null, hrefOf(row, ctx)])).toEqual([
      ["registered-vulnerabilities", "Vulnerabilities", `${VULNS}?env=prod`],
      ["registered-sboms", "SBOMs", `${SBOMS}?env=prod`],
      ["secrets", "Secrets", "/forge/p/shopfront/secrets?env=prod"],
      ["activity", "Activity", "/forge/p/shopfront/activity?env=prod"],
    ]);
    // A Security row joins Security alone, not Insights.
    const insights = hybridNav.items.find((item) => item.id === "insights")!;
    expect(childrenOf(insights, ctx).map((item) => item.id)).not.toContain("registered-vulnerabilities");
  });

  it("lights Vulnerabilities on the list and on one advisory, and SBOMs on its page", () => {
    unregister = registerSecurityNav();
    const lit = (pathname: string) => {
      const ctx = ctxAt(pathname);
      return { group: isCurrent(security(ctx)!, ctx), rows: rows(ctx).filter((row) => isCurrent(row, ctx)).map((row) => row.id) };
    };
    expect(lit(VULNS)).toEqual({ group: true, rows: ["registered-vulnerabilities"] });
    expect(lit(ADVISORY)).toEqual({ group: true, rows: ["registered-vulnerabilities"] });
    expect(lit(SBOMS)).toEqual({ group: true, rows: ["registered-sboms"] });
    expect(lit("/forge/p/shopfront/secrets")).toEqual({ group: true, rows: ["secrets"] });
    expect(lit("/forge/p/shopfront/domains")).toEqual({ group: false, rows: [] });
    // The Security pages are top-level pages, not a drill-in.
    expect(activeArea(hybridNav, ctxAt(VULNS))).toBeNull();
  });

  it("is registered by the module that mounts the console's routes", async () => {
    expect(consoleNavEntries().map((entry) => entry.id)).toEqual([]);
    await import("../../../../forgeConsoleRoutes");
    // Security's rows, then Observability › Uptime & Status page (registerStatusPageNav), registered beside it.
    expect(consoleNavEntries().map((entry) => entry.id)).toEqual(["vulnerabilities", "sboms", "status-page"]);
  });
});
