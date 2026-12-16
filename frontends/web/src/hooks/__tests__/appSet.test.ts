// Copyright (c) 2026 Reliant Labs

/** The set of apps the console shows as one (hooks/appSet.tsx): its environments, scopes and names. */

import { describe, expect, it } from "vitest";

import type { LiveEnv } from "@/services/forge/live";

import { resolveTarget, setMembersOf } from "@/components/Forge/Console/consoleAppSet";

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
});
