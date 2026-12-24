// @vitest-environment node
// Copyright (c) 2025 Reliant Labs

/**
 * The words around a console page (consoleCrumbs.ts): its breadcrumb, the
 * led console's grouped rework of it, and the plain line under its title.
 */

import { describe, expect, it } from "vitest";

import { consoleCrumbs, groupedCrumbs, PAGE_SUBTITLES, scopeRootLabel } from "../consoleCrumbs";
import { OBS_NAV_VIEWS } from "../paths";

const HUB = { open: { kind: "dashboard", dashKind: "release", key: "users" } as const, keys: ["users", "product", "acquisition"] };

describe("consoleCrumbs", () => {
  it("names the page, with its parent as a link", () => {
    expect(consoleCrumbs("shop", { kind: "obs-view", view: "traces" }, "prod")).toEqual([
      { label: "Observability", href: "/forge/p/shop/observability/dashboards?env=prod" },
      { label: "Traces" },
    ]);
    expect(consoleCrumbs("shop", { kind: "environment", env: "dev" }, "prod")).toEqual([
      { label: "Environments", href: "/forge/p/shop/environments?env=prod" },
      { label: "dev" },
    ]);
    expect(consoleCrumbs("shop", { kind: "dashboard", dashKind: "workspace", key: "checkout-latency" }, "prod", "Checkout latency")).toEqual([
      { label: "Observability", href: "/forge/p/shop/observability/dashboards?env=prod" },
      { label: "Dashboards", href: "/forge/p/shop/observability/dashboards?env=prod" },
      { label: "Checkout latency" },
    ]);
  });

  it("crumbs Storage, Data and the old Users page as themselves", () => {
    expect(consoleCrumbs("shop", { kind: "storage" }, "staging")).toEqual([{ label: "Storage" }]);
    expect(consoleCrumbs("shop", { kind: "data" }, "staging")).toEqual([{ label: "Data" }]);
    expect(consoleCrumbs("shop", { kind: "users" }, "staging")).toEqual([{ label: "Users" }]);
  });

  it("files a workload under the Overview scoped to its own environment", () => {
    const page = { kind: "workload" as const, env: "prod", name: "admin-server" };
    expect(consoleCrumbs("shop", page, "e2e")).toEqual([{ label: "Overview", href: "/forge/p/shop?env=prod" }, { label: "admin-server" }]);
  });
});

describe("groupedCrumbs", () => {
  it("puts a view under its variant group, a hub tab under Analytics, and a dashboard under Dashboards", () => {
    expect(groupedCrumbs({ kind: "obs-view", view: "errors" }, [])).toEqual([{ label: "Observability" }, { label: "Errors" }]);
    // Session replay's row is Insights' (U17).
    expect(groupedCrumbs({ kind: "obs-view", view: "sessions" }, [])).toEqual([{ label: "Insights" }, { label: "Sessions" }]);
    expect(groupedCrumbs({ kind: "obs-view", view: "logs" }, [])).toEqual([{ label: "Observability" }, { label: "Logs" }]);
    expect(groupedCrumbs({ kind: "dashboard", dashKind: "release", key: "users" }, [{ label: "Observability" }, { label: "Users" }], HUB)).toEqual([{ label: "Analytics" }, { label: "Users" }]);
    expect(groupedCrumbs({ kind: "dashboard", dashKind: "release", key: "api" }, [{ label: "Observability" }, { label: "Dashboards", href: "/d" }, { label: "api" }])).toEqual([
      { label: "Dashboards", href: "/d" },
      { label: "api" },
    ]);
    // Releases and Environments sit under Services ▾, whose own page the Services list keeps its own trail (U17).
    expect(groupedCrumbs({ kind: "releases" }, [{ label: "Releases" }])).toEqual([{ label: "Services" }, { label: "Releases" }]);
    expect(groupedCrumbs({ kind: "environment", env: "prod" }, [{ label: "Environments", href: "/e" }, { label: "prod" }])).toEqual([{ label: "Services" }, { label: "Environments", href: "/e" }, { label: "prod" }]);
    expect(groupedCrumbs({ kind: "services" }, [{ label: "Services" }])).toBeNull();
    expect(groupedCrumbs({ kind: "events" }, [{ label: "Product analytics" }, { label: "Events & metrics" }])).toEqual([{ label: "Analytics" }, { label: "Events & metrics" }]);
    expect(groupedCrumbs({ kind: "secrets" }, [{ label: "Secrets" }])).toBeNull();
  });
});

describe("PAGE_SUBTITLES", () => {
  it("has a plain line for every Observability view", () => {
    for (const view of OBS_NAV_VIEWS) expect(PAGE_SUBTITLES[view]).toBeTruthy();
  });
});

describe("scopeRootLabel", () => {
  it("names the scope as the sidebar does: the group, All projects only for all of them", () => {
    expect(scopeRootLabel({ mode: "many", count: 4, lensName: "Storefront" })).toBe("Storefront");
    expect(scopeRootLabel({ mode: "all", count: 4, lensName: null })).toBe("All projects");
    // A choice of several with no name (or a group still loading) counts them.
    expect(scopeRootLabel({ mode: "many", count: 4, lensName: null })).toBe("4 projects");
  });
});
