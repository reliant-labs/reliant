// Copyright (c) 2026 Reliant Labs

/**
 * The scope switcher's items. Apps no project contains are never items of
 * their own: one `apps` item counts those the Projects page will list.
 *
 * Both honor the person's hides (`sidebar.projects` hidden), as the project
 * selector and the Projects page do: Hide on the Projects page says "From this
 * list and the sidebar", and the switcher is the sidebar's project filter. A
 * hidden project is left out of browsing (and out of the ungrouped fold), a
 * search still finds it, and the project in view stays listed. A hidden app is
 * never counted: the Projects page leaves it out of a search too.
 */

import { describe, expect, it } from "vitest";
import { create } from "@bufbuild/protobuf";

import { HostedAppsState, ProjectSchema } from "@/gen/reliant/v1/project_pb";
import type { ScopeGroup } from "@/lib/projectGroups";
import { catalogFromResponse, listCatalog, type AppOnlyCatalogRow, type CatalogRow, type ProjectCatalogRow, type WireHostedApp } from "@/services/projects/catalog";
import { projectsPageSections } from "@/services/projects/projectsPage";
import type { Project } from "@/store/projectStore";

import { buildScopeItems, type ScopeItem } from "../ScopeSwitcher";

const project = (id: string, activityAt: number): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt,
  project: { id, name: id, path: `/${id}`, is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: false, tags: [] } as unknown as Project,
  shared: false,
  repos: [],
  apps: [],
  checkouts: [],
  hasCheckout: true,
});

const app = (name: string, activityAt: number): AppOnlyCatalogRow => ({
  kind: "app",
  key: `app:${name}`,
  name,
  activityAt,
  app: { name, link: null, state: "live", isStaticSite: false, environments: ["prod"] },
});

const rows: CatalogRow[] = [app("guides-sandbox-hosting", 4), project("keep-me", 3), project("old-sandbox", 2), app("ledger", 1)];

const listed = (items: ScopeItem[]) =>
  items.flatMap((item) => (item.type === "project" ? [item.key] : item.type === "fold" ? item.folded.map((r) => `fold:${r.key}`) : item.type === "apps" ? [`apps:${item.count}`] : []));

const platform: ScopeGroup = { id: "g1", name: "Platform", orgId: "org", createdBy: "me", visibility: "org", membership: "explicit", tagRule: [], memberIds: ["keep-me"], canEdit: true };

const build = (query: string, hidden: string[] = [], { keep = [] as string[], groups = [] as ScopeGroup[], from = rows } = {}) =>
  buildScopeItems({ rows: from, groups, tags: [], pinned: new Set(), hidden: new Set(hidden), query, showUngrouped: false, expanded: false, keep });

describe("the scope switcher's apps without a project", () => {
  it("are one item, after the projects, not a row each", () => {
    const items = build("");
    expect(listed(items)).toEqual(["keep-me", "old-sandbox", "apps:2"]);
    expect(items.map((item) => item.type)).toEqual(["all", "project", "project", "apps"]);
  });

  it("count the matches of a search, and are absent when none match", () => {
    expect(listed(build("sandbox"))).toEqual(["old-sandbox", "apps:1"]);
    expect(listed(build("keep"))).toEqual(["keep-me"]);
  });

  it("are absent with no app to count", () => {
    expect(listed(build("", [], { from: [project("keep-me", 1)] }))).toEqual(["keep-me"]);
    expect(listed(build("", ["app:ledger", "app:guides-sandbox-hosting"]))).toEqual(["keep-me", "old-sandbox"]);
  });

  it("are the count of the Projects page's fold: no hidden app, none scheduled for deletion", () => {
    const hosted = (name: string, over: Partial<WireHostedApp> = {}): WireHostedApp => ({ name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "", ...over });
    const catalog = catalogFromResponse({
      orgId: "org",
      hostedAppsState: HostedAppsState.OK,
      projects: [{ project: create(ProjectSchema, { id: "shop", name: "shop", path: "/shop" }), repos: [], apps: [], checkouts: [] }],
      unlinkedApps: [hosted("ledger", { environments: ["prod"] }), hosted("demo-01"), hosted("demo-02"), hosted("demo-03", { purgeAfter: "2026-03-08T12:00:00Z" })],
    });
    const hidden = new Set(["app:demo-02"]);
    for (const query of ["", "demo"]) {
      const fold = projectsPageSections(listCatalog(catalog, { pinned: new Set(), hidden }, { query })).find((section) => section.id === "apps")!;
      expect(listed(build(query, [...hidden], { from: catalog.rows }))).toContain(`apps:${fold.rows.length}`);
    }
  });
});

describe("the scope switcher's hidden rows", () => {
  it("leaves a hidden project out of browsing, and a hidden app out of the count", () => {
    expect(listed(build("", ["old-sandbox", "app:guides-sandbox-hosting"]))).toEqual(["keep-me", "apps:1"]);
  });

  it("leaves a hidden project out of the ungrouped fold too", () => {
    expect(listed(build("", [], { groups: [platform] }))).toEqual(["keep-me", "fold:old-sandbox", "apps:2"]);
    expect(listed(build("", ["old-sandbox"], { groups: [platform] }))).toEqual(["keep-me", "apps:2"]);
  });

  it("finds a hidden project by search, and never counts a hidden app", () => {
    expect(listed(build("sandbox", ["old-sandbox", "app:guides-sandbox-hosting"]))).toEqual(["old-sandbox"]);
  });

  it("keeps the project in view listed though hidden", () => {
    expect(listed(build("", ["old-sandbox"], { keep: ["old-sandbox"] }))).toEqual(["keep-me", "old-sandbox", "apps:2"]);
  });
});
