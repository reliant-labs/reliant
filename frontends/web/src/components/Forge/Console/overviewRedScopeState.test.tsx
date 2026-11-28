// Copyright (c) 2026 Reliant Labs

import { renderHook } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { SeveralApp } from "./severalProjects";
import { useOverviewRedScopeState } from "./ProjectsOverview";

const state = vi.hoisted(() => ({
  loading: false,
  orgId: "org",
  apps: [] as { name: string; envs: { name: string; id: string }[] }[],
}));
vi.mock("@/hooks/apps-queries", () => ({ useApps: () => state }));
vi.mock("@/hooks/observability-queries", () => ({
  useObservabilityOrg: () => ({ orgId: state.orgId }),
  usePanelQuery: vi.fn(),
}));

const projects = Array.from({ length: 51 }, (_, index) => ({ app: `project-${index}`, deployed: true })) as SeveralApp[];

describe("aggregate telemetry scope state", () => {
  beforeEach(() => {
    state.loading = false;
    state.orgId = "org";
    state.apps = projects.map((project) => ({ name: project.app, envs: [{ name: "prod", id: `env-${project.app}` }] }));
  });

  it("distinguishes 51 deployed projects from an empty deployed scope", () => {
    for (const mode of ["many", "all"] as const) {
      const { result, unmount } = renderHook(() => useOverviewRedScopeState(projects, mode));
      expect(result.current).toEqual({ scope: null, status: "limit" });
      unmount();
    }
    const { result } = renderHook(() => useOverviewRedScopeState([], "all"));
    expect(result.current).toEqual({ scope: null, status: "empty" });
  });

  it("waits for environments before reporting an empty scope", () => {
    state.loading = true;
    state.apps = [];
    const { result } = renderHook(() => useOverviewRedScopeState(projects, "many"));
    expect(result.current).toEqual({ scope: null, status: "loading" });
  });

  it("permits exactly 50 deployed projects", () => {
    const { result } = renderHook(() => useOverviewRedScopeState(projects.slice(0, 50), "many"));
    expect(result.current.status).toBe("ready");
    expect(result.current.scope?.envIds).toHaveLength(50);
    expect(result.current.scope?.projectIds).toHaveLength(50);
  });
});
