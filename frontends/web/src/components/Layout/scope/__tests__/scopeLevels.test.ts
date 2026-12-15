// Copyright (c) 2026 Reliant Labs

/**
 * THE BREADCRUMB'S LEVELS (mockups-nav nav-zoom-A): All projects → a group
 * (or a tag) → a project → a service, each level a way to move, and where a
 * move lands from the page on screen.
 */

import { describe, expect, it } from "vitest";

import type { Project } from "@/hooks/project-queries";
import type { ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";

import { scopeLevels } from "../ScopeBreadcrumb";
import { lensTarget, zoomTarget } from "../scopeActions";

const platform = { kind: "group", groupId: "g-platform" } as const;

describe("scopeLevels", () => {
  it("a group across its projects: All / Platform ⌄ / Project ⌄", () => {
    expect(scopeLevels({ mode: "many", lens: platform, count: 3, app: "forge", page: { kind: "overview" }, across: true })).toEqual([
      { kind: "all", current: false },
      { kind: "lens", lens: platform, current: true },
      { kind: "pick-project" },
    ]);
  });

  it("a project zoomed into from the group: All / Platform / project ⌄ / Service ⌄", () => {
    expect(scopeLevels({ mode: "one", lens: platform, count: 0, app: "control-plane", page: { kind: "overview" }, across: false })).toEqual([
      { kind: "all", current: false },
      { kind: "lens", lens: platform, current: false },
      { kind: "project", app: "control-plane", current: true },
      { kind: "pick-service", app: "control-plane" },
    ]);
  });

  it("a service: All / Platform / project / service ⌄", () => {
    const levels = scopeLevels({ mode: "one", lens: platform, count: 0, app: "control-plane", page: { kind: "workload", env: "prod", name: "admin-server" }, across: false });
    expect(levels.at(-2)).toEqual({ kind: "project", app: "control-plane", current: false });
    expect(levels.at(-1)).toEqual({ kind: "service", app: "control-plane", name: "admin-server", env: "prod" });
  });

  it("a page about one object of the group's projects names its project", () => {
    const levels = scopeLevels({ mode: "many", lens: platform, count: 3, app: "reliant", page: { kind: "release", version: "v1" }, across: false });
    expect(levels.map((l) => l.kind)).toEqual(["all", "lens", "project"]);
    expect(levels[1]).toMatchObject({ current: false });
  });

  it("without a lens: All projects, several chosen by hand, or one project", () => {
    expect(scopeLevels({ mode: "all", lens: null, count: 0, app: "shop", page: { kind: "services" }, across: true })).toEqual([{ kind: "all", current: true }]);
    expect(scopeLevels({ mode: "many", lens: null, count: 4, app: "shop", page: { kind: "overview" }, across: true })).toEqual([
      { kind: "all", current: false },
      { kind: "several", count: 4, current: true },
    ]);
    expect(scopeLevels({ mode: "one", lens: null, count: 0, app: "shop", page: { kind: "releases" }, across: false }).map((l) => l.kind)).toEqual(["all", "project"]);
  });
});

const row = (id: string, app: string | null): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt: 0,
  project: { id, name: id, path: `/${id}`, is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: !!app, forge_project_name: app ?? undefined } as Project,
  shared: false,
  repos: [],
  apps: app ? [{ name: app, link: "source", state: "live", isStaticSite: false, environments: ["prod"] }] : [],
  checkouts: [],
  hasCheckout: true,
});

const catalog: ProjectCatalog = { orgId: "org", hostedAppsState: "ok", rows: [row("p-forge", "forge"), row("p-cp", "control-plane"), row("p-docs", null)] };

describe("where a move lands", () => {
  it("showing a group from a chat goes to the chat home", () => {
    expect(lensTarget("/c/chat-1", ["p-forge"], catalog)).toBe("/");
  });

  it("showing a group from an app's console keeps the section, in a member's app", () => {
    expect(lensTarget("/forge/p/forge/releases", ["p-forge", "p-cp"], catalog)).toBe("/forge/p/forge/releases");
    expect(lensTarget("/forge/p/shop/releases/v1", ["p-cp"], catalog)).toBe("/forge/p/control-plane/releases");
  });

  it("any other page stays", () => {
    expect(lensTarget("/inbox", ["p-forge"], catalog)).toBeUndefined();
  });

  it("zooming into a project opens its app on the same section, else its Overview, else its chats", () => {
    expect(zoomTarget("/forge/p/forge/services", row("p-cp", "control-plane"))).toBe("/forge/p/control-plane/services");
    expect(zoomTarget("/inbox", row("p-cp", "control-plane"))).toBe("/forge/p/control-plane");
    expect(zoomTarget("/inbox", row("p-docs", null))).toBe("/forge/p/p-docs");
  });
});
