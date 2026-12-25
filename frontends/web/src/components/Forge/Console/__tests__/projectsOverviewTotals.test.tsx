// Copyright (c) 2026 Reliant Labs

/**
 * The Overview of several projects' requests: ONE observability read over
 * the apps it shows (QueryScope.project_ids for a chosen several, the org
 * for every project), narrowed to every shown app's environments in scope
 * (Workloads/blend/BlendedOverview.tsx groupRedScope). The page itself is
 * covered in Workloads/__tests__/BlendedOverview.test.tsx.
 */

import { describe, expect, it, vi } from "vitest";

import type { AppEnv } from "@/services/forge/apps";

vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());

const { groupRedScope } = await import("../../Workloads/blend/BlendedOverview");
const { wireScope } = await import("@/services/controlPlane/observability/api");

const env = (id: string, name = "prod"): AppEnv => ({ id, name, preview: false, verdict: "converged", release: "v1", links: [], loading: false, unread: false });
const shown = (app: string, envs: AppEnv[]) => ({ key: `p-${app}`, name: app, app, deployed: true, summary: { name: app, envs, previews: 0 }, envs });

describe("the Overview's requests across several projects", () => {
  it("reads once, scoped by project_ids to every shown app's environments", () => {
    expect(groupRedScope("org-1", [shown("shop", [env("shop-prod")]), shown("blog", [env("blog-prod")])], "many")).toEqual({
      orgId: "org-1",
      projectIds: ["blog", "shop"],
      envIds: ["blog-prod", "shop-prod"],
      filters: [],
    });
  });

  it("names no project for every project: the org, narrowed by the shown environments", () => {
    const scope = groupRedScope("org-1", [shown("shop", [env("shop-prod"), env("shop-staging", "staging")]), shown("blog", [env("blog-prod")])], "all");
    expect(scope).toEqual({ orgId: "org-1", envIds: ["blog-prod", "shop-prod", "shop-staging"], filters: [] });
    expect(scope).not.toHaveProperty("projectIds");
  });

  it("reads nothing before the org is known, with no environment, or past what one read may name", () => {
    expect(groupRedScope(null, [shown("shop", [env("shop-prod")])], "many")).toBeNull();
    expect(groupRedScope("org-1", [shown("shop", [])], "many")).toBeNull();
    const many = Array.from({ length: 51 }, (_, index) => env(`e${index}`, `env${index}`));
    expect(groupRedScope("org-1", [shown("shop", many)], "many")).toBeNull();
  });
});

describe("QueryScope on the wire", () => {
  const WINDOW = { startMs: 0, endMs: 1 };

  it("carries project_ids for several projects", () => {
    const wire = wireScope({ orgId: "org-1", projectIds: ["blog", "shop"], envIds: ["shop-prod"], filters: [] }, WINDOW);
    expect(wire).toMatchObject({ orgId: "org-1", projectIds: ["blog", "shop"], envIds: ["shop-prod"] });
    expect(wire.projectId).toBeUndefined();
  });

  it("never sends project_ids beside a project_id (the server refuses both), nor an empty list", () => {
    expect(wireScope({ orgId: "o", projectId: "shop", projectIds: ["blog"], envIds: [], filters: [] }, WINDOW)).not.toHaveProperty("projectIds");
    expect(wireScope({ orgId: "o", projectIds: [], envIds: [], filters: [] }, WINDOW)).not.toHaveProperty("projectIds");
  });
});
