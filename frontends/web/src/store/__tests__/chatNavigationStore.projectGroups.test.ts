/**
 * A group chat lives under its group (owner, 2026-12-16), and keyboard
 * next/prev walks the list in the order the sidebar renders it: a group's
 * lens lists the group's own section first (its chats read by group, whatever
 * their primary project), and one project's list leaves group chats out.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { create } from "@bufbuild/protobuf";

import { ListProjectGroupsRequestSchema, ListProjectGroupsResponseSchema, ProjectGroupSchema } from "../../gen/reliant/v1/project_group_pb";
import { chatKeys } from "../../hooks/chat-queries";
import { projectGroupServiceQueries } from "../../hooks/project-group-service-hooks_gen";
import { resetChatProjectFilterForTests } from "../../hooks/useChatProjectFilter";
import { chatListScope, groupChatListScope } from "../../lib/chatProjectFilter";
import { getOrgScope } from "../../lib/orgScope";
import { queryClient } from "../../lib/query-client";
import { publishShellScope, resetShellScopeForTests } from "../../lib/urlState/shellScopeStore";
import { useChatListPreferencesStore } from "../chatListPreferencesStore";
import { useChatNavigationStore } from "../chatNavigationStore";
import { useWorkspaceStateStore } from "../workspaceStateStore";

const nav = vi.hoisted(() => ({ opened: vi.fn(), activeChatId: null as string | null }));
vi.mock("../../lib/openChatInWorkspace", () => ({ openChatInWorkspace: nav.opened }));
vi.mock("../chatStore", () => ({ useChatStore: { getState: () => ({ activeChatId: nav.activeChatId }) } }));

const chat = (id: string, projectId: string, projectGroupId?: string) => ({
  id,
  title: id,
  projectId,
  projectGroupId,
  state: 0,
  unread: false,
  createdAt: "2024-01-01T00:00:00.000Z",
  updatedAt: "2024-01-01T00:00:00.000Z",
  lastMessageAt: "2024-01-01T00:00:00.000Z",
});

const envelope = (chats: ReturnType<typeof chat>[]) => ({ chats, total: chats.length, lastUserUpdateSequence: 1, mainWorktrees: [] });

/** The org's groups, as useProjectGroups last read them. */
function seedGroups() {
  const request = create(ListProjectGroupsRequestSchema, { orgId: getOrgScope().orgId ?? undefined });
  queryClient.setQueryData(
    projectGroupServiceQueries.listProjectGroups(request).queryKey,
    create(ListProjectGroupsResponseSchema, {
      groups: [create(ProjectGroupSchema, { id: "g1", name: "Platform", memberProjectIds: ["p-1", "p-2"] })],
    }),
  );
}

describe("chatNavigationStore and project groups", () => {
  beforeEach(() => {
    queryClient.clear();
    nav.opened.mockReset();
    nav.activeChatId = null;
    resetChatProjectFilterForTests();
    useChatListPreferencesStore.setState({ viewMode: "grouped", sortOrder: "alphabetical_asc" });
    useWorkspaceStateStore.setState({ projectFilterId: null, machineFilterIds: null });
    seedGroups();
  });

  afterEach(() => {
    queryClient.clear();
    resetChatProjectFilterForTests();
    resetShellScopeForTests();
  });

  it("in a group's lens walks the group's section first, its chats read by group", async () => {
    publishShellScope({ scope: { mode: "many", projectIds: ["p-1", "p-2"] }, focus: null, lens: { kind: "group", groupId: "g1" } });
    queryClient.setQueryData(chatKeys.list(chatListScope(["p-1", "p-2"])), envelope([chat("a-plain", "p-1"), chat("y-group", "p-1", "g1")]));
    // A chat of the group whose primary left the group: only the group's own list has it.
    queryClient.setQueryData(chatKeys.list(groupChatListScope("g1")), envelope([chat("z-group", "p-9", "g1"), chat("y-group", "p-1", "g1")]));

    await useChatNavigationStore.getState().navigateNext();
    expect(nav.opened).toHaveBeenLastCalledWith(expect.objectContaining({ id: "y-group" }));
    nav.activeChatId = "y-group";
    await useChatNavigationStore.getState().navigateNext();
    expect(nav.opened).toHaveBeenLastCalledWith(expect.objectContaining({ id: "z-group" }));
    nav.activeChatId = "z-group";
    await useChatNavigationStore.getState().navigateNext();
    expect(nav.opened).toHaveBeenLastCalledWith(expect.objectContaining({ id: "a-plain" }));
  });

  it("in one project leaves the group's chats out", async () => {
    publishShellScope({ scope: { mode: "one", projectId: "p-1" }, focus: null });
    queryClient.setQueryData(chatKeys.list("p-1"), envelope([chat("a-group", "p-1", "g1"), chat("b-plain", "p-1")]));

    await useChatNavigationStore.getState().navigateNext();
    expect(nav.opened).toHaveBeenLastCalledWith(expect.objectContaining({ id: "b-plain" }));
  });

  it("a chat of a group not seen stays in its project's list", async () => {
    publishShellScope({ scope: { mode: "one", projectId: "p-1" }, focus: null });
    queryClient.setQueryData(chatKeys.list("p-1"), envelope([chat("a-gone", "p-1", "g-deleted"), chat("b-plain", "p-1")]));

    await useChatNavigationStore.getState().navigateNext();
    expect(nav.opened).toHaveBeenLastCalledWith(expect.objectContaining({ id: "a-gone" }));
  });
});
