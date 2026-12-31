// Copyright (c) 2026 Reliant Labs

/**
 * A group everyone in the org sees, holding projects private to the person
 * looking at it, says so on the group's own page, with the button that shares
 * them: no Edit group first.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";

import type { ScopeGroup } from "@/lib/projectGroups";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({ groups: [] as ScopeGroup[], projects: [] as Project[], update: vi.fn() }));
vi.mock("@/services/controlPlane/config", () => ({ hasControlPlane: true }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ active: { id: "org", name: "Acme" } }) }));
vi.mock("@/hooks/project-queries", () => ({ useProjects: () => ({ projects: state.projects, isLoading: false, error: null, refetch: vi.fn() }) }));
vi.mock("@/hooks/project-group-service-hooks_gen", () => ({ useUpdateProjectGroup: () => ({ mutate: state.update, isPending: false, error: null }) }));
vi.mock("../scopeActions", () => ({
  useScopeGroups: () => ({ groups: state.groups, loaded: true, available: true }),
  useScopeNow: () => ({ scope: { mode: "many" }, lens: { kind: "group", groupId: "g1" } }),
}));

const { GroupShareWarning } = await import("../GroupShareWarning");

const project = (id: string, over: Partial<Project> = {}) => ({ id, name: id, org_id: "org", ...over }) as Project;
const group = (over: Partial<ScopeGroup> = {}): ScopeGroup => ({
  id: "g1",
  name: "Reliant Labs",
  visibility: "org",
  membership: "explicit",
  tagRule: [],
  memberIds: ["reliant", "forge", "theirs"],
  canEdit: true,
  ...over,
});

const show = () =>
  render(
    <QueryClientProvider client={new QueryClient()}>
      <GroupShareWarning />
    </QueryClientProvider>,
  );

beforeEach(() => {
  state.groups = [group()];
  state.projects = [project("reliant"), project("forge"), project("theirs", { viewer_access: true, visibility: "org" })];
  state.update.mockReset();
});

describe("GroupShareWarning", () => {
  it("names the person's private projects and shares them in the group's own request", () => {
    show();
    const warning = screen.getByTestId("group-share-warning");
    expect(warning).toHaveTextContent("Members of Acme can’t see 2 projects in this group");
    expect(warning).toHaveTextContent("private to you: reliant, forge.");

    fireEvent.click(screen.getByRole("button", { name: "Share 2 projects…" }));
    expect(state.update).not.toHaveBeenCalled();
    // One unticked stays private, even though the group goes on sharing what is added.
    fireEvent.click(screen.getByTestId("group-share-candidate-forge"));
    fireEvent.click(screen.getByTestId("group-share-confirm"));
    expect(state.update).toHaveBeenCalledWith(
      expect.objectContaining({ groupId: "g1", shareProjectIds: ["reliant"], keepPrivateProjectIds: ["forge"], shareAddedProjects: true }),
      expect.anything(),
    );
  });

  it.each([
    ["only the person sees the group", { visibility: "private" as const }],
    ["the person cannot edit it", { canEdit: false }],
  ])("says nothing when %s", (_, over) => {
    state.groups = [group(over)];
    show();
    expect(screen.queryByTestId("group-share-warning")).toBeNull();
  });

  it("says nothing when everything of theirs in it is shared", () => {
    state.projects = [project("reliant", { visibility: "org" }), project("forge", { visibility: "org" })];
    show();
    expect(screen.queryByTestId("group-share-warning")).toBeNull();
  });
});
