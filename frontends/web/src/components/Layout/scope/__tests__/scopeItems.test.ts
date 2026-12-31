// Copyright (c) 2026 Reliant Labs

/**
 * The scope switcher's rows honor the person's hides (`sidebar.projects`
 * hidden), as the project selector and the Projects page do: Hide on the
 * Projects page says "From this list and the sidebar", and the switcher is
 * the sidebar's project filter. A hidden row is left out of browsing (and
 * out of the ungrouped fold), a search still finds it, and the project in
 * view stays listed.
 */

import { describe, expect, it } from "vitest";

import type { ScopeGroup } from "@/lib/projectGroups";
import type { AppOnlyCatalogRow, CatalogRow, ProjectCatalogRow } from "@/services/projects/catalog";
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

const rows: CatalogRow[] = [project("keep-me", 3), project("old-sandbox", 2), app("guides-sandbox-hosting", 1)];

const listed = (items: ScopeItem[]) => items.flatMap((item) => (item.type === "project" || item.type === "app" ? [item.key] : item.type === "fold" ? item.folded.map((r) => `fold:${r.key}`) : []));

const platform: ScopeGroup = { id: "g1", name: "Platform", visibility: "org", membership: "explicit", tagRule: [], memberIds: ["keep-me"], canEdit: true };

const build = (query: string, hidden: string[], { keep = [] as string[], groups = [] as ScopeGroup[] } = {}) =>
  buildScopeItems({ rows, groups, tags: [], pinned: new Set(), hidden: new Set(hidden), query, showUngrouped: false, expanded: false, keep });

describe("the scope switcher's hidden rows", () => {
  it("leaves a hidden project and a hidden app out of browsing", () => {
    expect(listed(build("", ["old-sandbox", "app:guides-sandbox-hosting"]))).toEqual(["keep-me"]);
  });

  it("leaves them out of the ungrouped fold too", () => {
    expect(listed(build("", ["app:guides-sandbox-hosting"], { groups: [platform] }))).toEqual(["keep-me", "fold:old-sandbox"]);
  });

  it("finds a hidden row by search", () => {
    expect(listed(build("sandbox", ["old-sandbox", "app:guides-sandbox-hosting"]))).toEqual(["old-sandbox", "app:guides-sandbox-hosting"]);
  });

  it("keeps the project in view listed though hidden", () => {
    expect(listed(build("", ["old-sandbox", "app:guides-sandbox-hosting"], { keep: ["old-sandbox"] }))).toEqual(["keep-me", "old-sandbox"]);
  });
});
