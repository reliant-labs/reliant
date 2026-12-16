// Copyright (c) 2026 Reliant Labs

/** The set of apps the console shows as one (hooks/appSet.tsx): its environments, scopes and names. */

import { describe, expect, it } from "vitest";

import type { LiveEnv } from "@/services/forge/live";
import type { AppChipModel, ProjectCatalogRow } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";
import { setAppOf } from "@/components/Layout/sidebar/shellProject";

import { resolveTarget, setMembersOf } from "@/components/Forge/Console/consoleAppSet";
import { admitSeveral } from "@/components/Forge/Console/severalProjects";

import { canonicalEnvId, expandEnvIds, mergedEnvId, mergeLiveEnvs, ownerOf, ownersOf, qualify, resolveScope, type AppSetValue } from "../appSet";

const env = (project: string, name: string, over: Partial<LiveEnv> = {}): LiveEnv =>
  ({
    id: `${project}-${name}`,
    name,
    project,
    kind: "persistent",
    declared: true,
    declaredBy: null,
    release: "v1",
    releaseProvenance: null,
    promotedByActor: "",
    promotedByUserId: "",
    phase: "succeeded",
    observed: { state: "unknown" },
    drift: { state: "not-reported" },
    driftDetail: "",
    provenance: "",
    holds: [],
    ...over,
  }) as LiveEnv;

function setOf(byApp: { app: string; envs: LiveEnv[] }[], naming = { workloads: new Map(), versions: new Map() }): AppSetValue {
  const merged = mergeLiveEnvs("shop", byApp, naming);
  return {
    focus: "shop",
    members: byApp.map(({ app }) => ({ app, name: app, key: `p-${app}`, projectId: `p-${app}` })),
    beyondCap: 0,
    appOfEnv: merged.appOfEnv,
    membersOfEnv: merged.membersOfEnv,
    liveView: {} as never,
    naming,
  };
}

describe("a set's environments", () => {
  it("merge by name: one per name, the member that moved last, the worst phase", () => {
    const { envs } = mergeLiveEnvs("shop", [
      { app: "shop", envs: [env("shop", "prod", { release: "v1.2", promotedAt: "2026-12-10T00:00:00Z" }), env("shop", "dev")] },
      { app: "blog", envs: [env("blog", "prod", { release: "v0.9", promotedAt: "2026-12-12T00:00:00Z", phase: "degraded" })] },
    ]);
    expect(envs.map((e) => e.id).sort()).toEqual([mergedEnvId("dev"), mergedEnvId("prod")]);
    const prod = envs.find((e) => e.name === "prod")!;
    expect(prod).toMatchObject({ project: "shop", release: "v0.9", phase: "degraded" });
  });

  it("never send a merged id: it expands to the members', and a member's maps back", () => {
    const set = setOf([
      { app: "shop", envs: [env("shop", "prod")] },
      { app: "blog", envs: [env("blog", "prod"), env("blog", "staging")] },
    ]);
    expect(expandEnvIds(set, [mergedEnvId("prod")]).sort()).toEqual(["blog-prod", "shop-prod"]);
    expect(expandEnvIds(set, [mergedEnvId("nope")])).toEqual([]);
    expect(canonicalEnvId(set, "blog-staging")).toBe(mergedEnvId("staging"));
    expect(expandEnvIds(null, [mergedEnvId("prod")])).toEqual([mergedEnvId("prod")]);
  });

  it("read the focus as every member (project_ids), and leave any other scope alone", () => {
    const set = setOf([
      { app: "shop", envs: [env("shop", "prod")] },
      { app: "blog", envs: [env("blog", "prod")] },
    ]);
    expect(resolveScope(set, { orgId: "o", projectId: "shop", envIds: [mergedEnvId("prod")], filters: [] })).toEqual({
      orgId: "o",
      projectIds: ["shop", "blog"],
      envIds: ["shop-prod", "blog-prod"],
      filters: [],
    });
    const other = { orgId: "o", projectId: "else", envIds: [], filters: [] };
    expect(resolveScope(set, other)).toBe(other);
    expect(resolveScope(null, other)).toBe(other);
  });
});

describe("a set's names", () => {
  const workloads = ownersOf(
    [
      { app: "shop", name: "api" },
      { app: "blog", name: "api" },
      { app: "blog", name: "worker" },
    ],
    (item) => item.app,
    (item) => item.name,
  );
  const set = setOf([{ app: "shop", envs: [] }, { app: "blog", envs: [] }], { workloads, versions: new Map() });

  it("are qualified only where two members use one", () => {
    expect(qualify(set, "workloads", "blog", "api")).toBe("blog/api");
    expect(qualify(set, "workloads", "blog", "worker")).toBe("worker");
    expect(qualify(null, "workloads", "blog", "api")).toBe("api");
  });

  it("read back to their owner and the name it knows", () => {
    expect(ownerOf(set, "workloads", "blog/api")).toEqual({ app: "blog", name: "api" });
    expect(ownerOf(set, "workloads", "worker")).toEqual({ app: "blog", name: "worker" });
  });

  it("open an object in its own member", () => {
    expect(resolveTarget(set, "shop", { kind: "service", name: "blog/api" })).toEqual({ app: "blog", page: { kind: "service", name: "api" } });
    expect(resolveTarget(set, "shop", { kind: "services" })).toEqual({ app: "shop", page: { kind: "services" } });
    expect(resolveTarget(null, "shop", { kind: "service", name: "blog/api" })).toEqual({ app: "shop", page: { kind: "service", name: "blog/api" } });
  });
});

describe("a set's members", () => {
  it("are each app once, the most recently deployed first beyond the cap", () => {
    const apps = Array.from({ length: 14 }, (_, i) => ({ key: `p${i}`, name: `a${i}`, app: `a${i}` }));
    const deployed = new Map(apps.map((a, i) => [a.app, new Date(Date.UTC(2026, 0, i + 1)).toISOString()]));
    const { members, beyondCap } = setMembersOf([...apps, apps[0]!], deployed);
    expect(members).toHaveLength(12);
    expect(beyondCap).toBe(2);
    expect(members.map((m) => m.app)).not.toContain("a0");
    expect(members.map((m) => m.app)).not.toContain("a1");
  });

  it("beyond the cap order by the catalog's lastDeployedAt, ties by name, whatever the shell's order", () => {
    const at = new Date(Date.UTC(2026, 0, 1)).toISOString();
    // 13 apps deployed at the same instant, listed in reverse name order.
    const apps = Array.from({ length: 13 }, (_, i) => ({ key: `p${i}`, name: `a${String(i).padStart(2, "0")}`, app: `a${String(i).padStart(2, "0")}`, lastDeployedAt: at })).reverse();
    const { members, beyondCap } = setMembersOf(apps);
    expect(beyondCap).toBe(1);
    expect(members.map((m) => m.app)).not.toContain("a12");
    // A newer deploy wins over the name.
    const newer = setMembersOf([...apps, { key: "pz", name: "zz", app: "zz", lastDeployedAt: new Date(Date.UTC(2026, 0, 2)).toISOString() }]);
    expect(newer.members.map((m) => m.app)).toContain("zz");
    expect(newer.members.map((m) => m.app)).not.toContain("a11");
  });
});

describe("what a project brings into a set (setAppOf)", () => {
  const hosted = (name: string, deployed: boolean) => ({ name, createdAt: "", ...(deployed ? { lastDeployedAt: "2026-01-01T00:00:00Z" } : {}), environments: [], hasStaticSite: false, sources: [], warning: "" });
  const chip = (name: string, link: AppChipModel["link"], state: AppChipModel["state"], over: Partial<AppChipModel> = {}): AppChipModel => ({
    name,
    link,
    state,
    isStaticSite: false,
    environments: [],
    repoId: "r-own",
    subpath: "",
    ...(link === "source" || link === "name" ? { hosted: hosted(name, state === "live") } : {}),
    ...over,
  });
  const row = (apps: AppChipModel[], project: Partial<Project> = {}, shared = false): ProjectCatalogRow => ({
    kind: "project",
    key: "p1",
    name: "payments",
    activityAt: 0,
    project: { id: "p1", name: "payments", path: "/code/payments", is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: true, forge_project_name: "payments", ...project } as Project,
    shared,
    repos: [{ id: "r-own", name: "payments", relativePath: "", remote: "github.com/acme/payments" }],
    apps,
    checkouts: [],
    hasCheckout: true,
  });

  it("is its own app deployed from its code, or owned by it, deployed or not", () => {
    expect(setAppOf(row([chip("payments", "source", "live")]))?.name).toBe("payments");
    expect(setAppOf(row([chip("payments", "source", "not_deployed")]))?.name).toBe("payments");
    expect(setAppOf(row([chip("payments", "name", "live", { owns: true })]))?.name).toBe("payments");
    // Shared with me, deployed from its code in this org: its app.
    expect(setAppOf(row([chip("payments", "source", "live")], {}, true))?.name).toBe("payments");
  });

  it("is nothing for a same-named app of another repository, a name alone, a moved app or an unread org", () => {
    expect(setAppOf(row([chip("payments", "name", "live")]))).toBeNull();
    expect(setAppOf(row([chip("payments", "name", "live")], {}, true))).toBeNull();
    // Code only: no chip, and neither the forge.yaml name nor the project's name stands in.
    expect(setAppOf(row([]))).toBeNull();
    expect(setAppOf(row([], { is_forge: false, forge_project_name: "" }))).toBeNull();
    // Retired by an org move: the org's list no longer has it.
    expect(setAppOf(row([chip("payments", "not_hosted", "not_deployed")]))).toBeNull();
    expect(setAppOf(row([chip("payments", "source", "no_access", { hosted: undefined })]))).toBeNull();
    // A nested repository's app is that repository's, not the project's.
    expect(setAppOf(row([chip("vendored", "source", "live", { repoId: "r-nested" })], { forge_project_name: "" }))).toBeNull();
  });

  it("of a catalog of another org than the console's: none, every project named", () => {
    const rows = [row([chip("payments", "source", "live")]), { ...row([chip("ledger", "source", "live")]), key: "p2", name: "ledger" }];
    expect(admitSeveral(rows, "org-a", "org-a").apps.map((app) => app.app)).toEqual(["payments", "ledger"]);
    expect(admitSeveral(rows, "org-elsewhere", "org-a")).toEqual({ apps: [], skipped: ["payments", "ledger"], projects: 2 });
    // No org to compare (a server with no control plane): the chips decide.
    expect(admitSeveral(rows, "org-a", null).apps).toHaveLength(2);
    expect(admitSeveral([row([chip("payments", "name", "live")])], "org-a", "org-a")).toEqual({ apps: [], skipped: ["payments"], projects: 1 });
  });
});
