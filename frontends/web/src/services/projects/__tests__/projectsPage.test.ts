// Copyright (c) 2025 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { HostedAppsState, ProjectAppLink, ProjectSchema } from "@/gen/reliant/v1/project_pb";

import { catalogFromResponse, listCatalog, type WireHostedApp, type WireProjectWithApps } from "../catalog";
import { appCount, appSourceRemote, appTally, appTallyLabel, cloneUrlOf, projectsPageSections, visibleRows } from "../projectsPage";

function hosted(name: string, over: Partial<WireHostedApp> = {}): WireHostedApp {
  return { name, createdAt: "2026-01-01T00:00:00Z", environments: [], hasStaticSite: false, sources: [], warning: "", ...over };
}

function project(id: string, lastActive: string, over: { viewerAccess?: boolean; apps?: WireProjectWithApps["apps"] } = {}): WireProjectWithApps {
  return {
    project: create(ProjectSchema, {
      id,
      name: id,
      path: `/home/me/${id}`,
      lastActive,
      createdAt: "2025-01-01T00:00:00Z",
      updatedAt: "2025-01-01T00:00:00Z",
      viewerAccess: over.viewerAccess ?? false,
    }),
    repos: [],
    apps: over.apps ?? [],
    checkouts: [],
  };
}

const CATALOG = catalogFromResponse({
  orgId: "org-1",
  hostedAppsState: HostedAppsState.OK,
  projects: [
    project("mine-old", "2026-01-01T00:00:00Z", {
      apps: [{ name: "shop", repoId: "r", subpath: "", link: ProjectAppLink.SOURCE, hosted: hosted("shop", { lastDeployedAt: "2026-01-02T00:00:00Z" }) }],
    }),
    project("mine-new", "2026-03-01T00:00:00Z"),
    project("theirs", "2026-02-01T00:00:00Z", { viewerAccess: true }),
  ],
  unlinkedApps: [
    hosted("ci-only", { environments: ["prod"], sources: [{ remote: "", subpath: "", commit: "a", lastSeenAt: "" }, { remote: "github.com/acme/ci", subpath: "app", commit: "b", lastSeenAt: "" }] }),
    hosted("shop", { environments: ["prod"] }),
  ],
});

/** The org's mess: a live app, two with no live environment, one scheduled for deletion, and a project with no deployed app. */
const MESSY = catalogFromResponse({
  orgId: "org-1",
  hostedAppsState: HostedAppsState.OK,
  projects: [
    project("mine", "2026-03-01T00:00:00Z", {
      apps: [{ name: "draft", repoId: "r", subpath: "", link: ProjectAppLink.NOT_HOSTED }],
    }),
  ],
  unlinkedApps: [
    hosted("live", { environments: ["prod"], lastDeployedAt: "2026-02-01T00:00:00Z" }),
    hosted("idle-a", { createdAt: "2026-01-03T00:00:00Z" }),
    hosted("idle-b", { createdAt: "2026-01-02T00:00:00Z" }),
    hosted("going", { purgeAfter: "2026-03-08T00:00:00Z" }),
  ],
});

describe("projectsPageSections", () => {
  it("splits the listed rows into your projects, shared, and apps without a project, in that order", () => {
    const sections = projectsPageSections(listCatalog(CATALOG, { pinned: new Set(), hidden: new Set() }));
    expect(sections.map((s) => [s.id, s.label, s.rows.map((r) => r.row.key)])).toEqual([
      ["yours", "Your projects", ["mine-new", "mine-old"]],
      ["shared", "Shared with the org", ["theirs"]],
      ["apps", "Apps without a project", ["app:ci-only", "app:shop"]],
    ]);
  });

  it("keeps a pinned row first within its own section, never across one", () => {
    const sections = projectsPageSections(listCatalog(CATALOG, { pinned: new Set(["mine-old", "app:shop"]), hidden: new Set() }));
    expect(sections[0].rows.map((r) => r.row.key)).toEqual(["mine-old", "mine-new"]);
    expect(sections[2].rows.map((r) => r.row.key)).toEqual(["app:shop", "app:ci-only"]);
  });

  it("folds every app-only row into one section, the live ones first; never a project", () => {
    const sections = projectsPageSections(listCatalog(MESSY, { pinned: new Set(), hidden: new Set() }));
    expect(sections.map((s) => [s.id, s.label, s.folded ?? false, s.rows.map((r) => r.row.key)])).toEqual([
      ["yours", "Your projects", false, ["mine"]],
      ["apps", "Apps without a project", true, ["app:live", "app:idle-a", "app:idle-b"]],
    ]);
  });

  it("keeps the live apps first, and the list's own order within each part", () => {
    // A pinned app with nothing deployed leads the list, but not the running ones.
    const listed = listCatalog(MESSY, { pinned: new Set(["app:idle-b"]), hidden: new Set() });
    expect(listed.map((r) => r.row.key)).toEqual(["app:idle-b", "mine", "app:live", "app:idle-a"]);
    expect(projectsPageSections(listed)[1].rows.map((r) => r.row.key)).toEqual(["app:live", "app:idle-b", "app:idle-a"]);
  });

  it("lists no app scheduled for deletion in any section", () => {
    const keys = projectsPageSections(listCatalog(MESSY, { pinned: new Set(), hidden: new Set() })).flatMap((s) => s.rows.map((r) => r.row.key));
    expect(keys).not.toContain("app:going");
  });

  it("keeps a closed fold's rows out of sight, and in it once opened", () => {
    const sections = projectsPageSections(listCatalog(MESSY, { pinned: new Set(), hidden: new Set() }));
    expect(visibleRows(sections, () => false).map((r) => r.row.key)).toEqual(["mine"]);
    expect(visibleRows(sections, (id) => id === "apps").map((r) => r.row.key)).toEqual(["mine", "app:live", "app:idle-a", "app:idle-b"]);
  });

  it("leaves empty sections out", () => {
    const listed = listCatalog(CATALOG, { pinned: new Set(), hidden: new Set() }, { filter: "code_only" });
    expect(projectsPageSections(listed).map((s) => s.id)).toEqual(["yours", "shared"]);
    expect(projectsPageSections([])).toEqual([]);
  });
});

describe("Get the code", () => {
  it("clones from the newest source that has a remote", () => {
    const ci = CATALOG.rows.find((r) => r.key === "app:ci-only");
    expect(ci?.kind).toBe("app");
    if (ci?.kind !== "app") return;
    expect(appSourceRemote(ci.app)).toBe("github.com/acme/ci");
    expect(cloneUrlOf("github.com/acme/ci")).toBe("https://github.com/acme/ci");
  });

  it.each([
    "gitlab.example.com/group/sub/repo",
    "git.example.com:8443/acme/repo.git",
  ])("clones a canonical remote (%s)", (remote) => {
    expect(cloneUrlOf(remote)).toBe(`https://${remote}`);
  });

  it.each([
    "https://github.com/acme/ci",
    "user:token@github.com/acme/ci",
    "github.com@evil.example/acme/ci",
    "evil.example/../github.com/acme",
    "github.com/acme/ci?ref=x",
    "github.com/acme/ci#x",
    "github.com/acme",
    "localhost/acme/ci",
    "github.com\\acme\\ci",
    "javascript:alert(1)//x/y",
    "",
  ])("offers no clone URL for a remote that is not canonical (%s)", (remote) => {
    expect(cloneUrlOf(remote)).toBeNull();
  });

  it("has no remote for an app with no recorded source", () => {
    const shop = CATALOG.rows.find((r) => r.key === "app:shop");
    if (shop?.kind !== "app") throw new Error("fixture");
    expect(appSourceRemote(shop.app)).toBeNull();
  });
});

describe("appTally", () => {
  const NONE = { pinned: new Set<string>(), hidden: new Set<string>() };

  it("counts deployed by a live environment, as the fold's select button does, each name once, and says how many undeployed are a project's", () => {
    const tally = appTally(listCatalog(MESSY, NONE), "ok");
    expect(tally).toEqual({ known: true, total: 4, deployed: 1, notDeployed: 3, notDeployedInProjects: 1 });
    expect(appTallyLabel(tally)).toBe("1 deployed app · 3 not deployed (1 in projects)");
  });

  it("leaves out an app scheduled for deletion, a project's chip of one included, and an app two projects hold counts once", () => {
    const catalog = catalogFromResponse({
      orgId: "org-1",
      hostedAppsState: HostedAppsState.OK,
      projects: [
        project("a", "2026-03-01T00:00:00Z", {
          apps: [
            { name: "shop", repoId: "r", subpath: "", link: ProjectAppLink.SOURCE, hosted: hosted("shop", { environments: ["prod"] }) },
            { name: "going", repoId: "r", subpath: "old", link: ProjectAppLink.SOURCE, hosted: hosted("going", { environments: ["prod"], purgeAfter: "2026-03-08T00:00:00Z" }) },
          ],
        }),
        project("b", "2026-02-01T00:00:00Z", { apps: [{ name: "shop", repoId: "r2", subpath: "", link: ProjectAppLink.NAME, hosted: hosted("shop", { environments: ["prod"] }) }] }),
      ],
      // Deployed once, every environment since deleted: not deployed, whatever lastDeployedAt says.
      unlinkedApps: [hosted("ledger", { environments: ["prod"] }), hosted("idle", { lastDeployedAt: "2026-01-01T00:00:00Z" })],
    });
    const tally = appTally(listCatalog(catalog, NONE), "ok");
    expect(tally).toEqual({ known: true, total: 3, deployed: 2, notDeployed: 1, notDeployedInProjects: 0 });
    expect(appTallyLabel(tally)).toBe("2 deployed apps · 1 not deployed");
  });

  it("leaves out the second part when nothing is undeployed, and says only how many when the org's apps were not read", () => {
    expect(appTallyLabel({ known: true, total: 3, deployed: 3, notDeployed: 0, notDeployedInProjects: 0 })).toBe("3 deployed apps");
    expect(appTallyLabel(appTally(listCatalog(MESSY, NONE), "unavailable"))).toBe("4 apps");
    expect(appTallyLabel(appTally([], "ok"))).toBe("");
  });
});

describe("appCount", () => {
  it("counts an app once however many rows hold it", () => {
    expect(appCount(listCatalog(CATALOG, { pinned: new Set(), hidden: new Set() }))).toBe(2);
  });
});
