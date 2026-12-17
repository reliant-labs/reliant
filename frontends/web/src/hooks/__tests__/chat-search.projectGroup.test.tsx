/**
 * Chat search is group-aware (project groups, owner 2026-12-16: a group chat
 * lives under its group). In a group's lens it searches the lens's projects
 * (compatible single-project reads) and the group's chats (project_group_id), as the
 * lens's list reads them; in one project's scope the sidebar's rule leaves a
 * group chat out, even when its primary is that project.
 */
import type { ReactNode } from "react";
import { cleanup, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://cp.test", hasControlPlane: true }));

import type { SearchChatsRequest } from "@/gen/reliant/v1/chat_pb";
import { chatListScope, EMPTY_CHAT_SCOPE } from "@/lib/chatProjectFilter";
import { setTransport } from "@/lib/connect";
import { queryClient } from "@/lib/query-client";
import { scopeListsGroupChat } from "@/lib/sidebarGroups";
import { mockTransport } from "@/lib/test-utils";
import { bindActiveOrgUser, setEffectiveOrg, useActiveOrgStore } from "@/store/activeOrgStore";
import type { Chat } from "@/types/chat";
import { useChatSearch } from "../chat-pull-queries";

function wrapper({ children }: { children: ReactNode }) {
  return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>;
}

const chat = (id: string, projectId: string, minute: number, projectGroupId?: string) => ({
  id,
  title: `needle ${id}`,
  projectId,
  projectGroupId,
  updatedAt: `2026-12-16T09:${String(minute).padStart(2, "0")}:00Z`,
  lastActive: `2026-12-16T09:${String(minute).padStart(2, "0")}:00Z`,
});

// p1 and p2 are the lens's members; g1 its group.
const plainP1 = chat("plain-p1", "p1", 1);
const g1OnP1 = chat("g1-on-p1", "p1", 2, "g1");
const g1OnOutside = chat("g1-on-p9", "p9", 3, "g1");
const g2OnP2 = chat("g2-on-p2", "p2", 4, "g2");
const g2OnOutside = chat("g2-on-p9", "p9", 5, "g2");
const plainOutside = chat("plain-p9", "p9", 6);
const everyChat = [plainP1, g1OnP1, g1OnOutside, g2OnP2, g2OnOutside, plainOutside];

const requests: SearchChatsRequest[] = [];
let oldServer = false;
let saturated = false;

/** The server's SearchChats over everyChat, newest first. */
function searchChats(req: SearchChatsRequest) {
  requests.push(req);
  const projects = [req.projectId, ...(oldServer ? [] : req.projectIds)].filter(Boolean);
  const group = oldServer ? "" : (req.projectGroupId ?? "");
  // Enough newer unrelated ordinary chats to consume an unscoped request's
  // entire limit. Filtering an unscoped answer alone would lose member hits.
  const outside = saturated
    ? Array.from({ length: 40 }, (_, i) => chat(`outside-${i}`, "p9", 10 + i))
    : [];
  const chats = [...everyChat, ...outside]
    .filter((c) => (projects.length === 0 || projects.includes(c.projectId)) && (!group || c.projectGroupId === group))
    .reverse();
  return { chats: chats.slice(0, req.limit), total: chats.length };
}

beforeEach(() => {
  requests.length = 0;
  oldServer = false;
  saturated = false;
  queryClient.clear();
  useActiveOrgStore.setState({ userId: null, chosenId: null, effectiveId: null, resolved: false, failure: null });
  bindActiveOrgUser("alice");
  setEffectiveOrg("org-a");
  setTransport(
    mockTransport({
      "ChatService.ListChats": () => ({ chats: [], lastUserUpdateSequence: 0n, mainWorktrees: [] }),
      "ChatService.SearchChats": (req) => searchChats(req as SearchChatsRequest),
    }),
  );
});

afterEach(() => {
  cleanup();
  setTransport(null);
  queryClient.clear();
  useActiveOrgStore.setState({ userId: null, chosenId: null, effectiveId: null, resolved: false, failure: null });
});

const groups = [
  { id: "g1", name: "Platform" },
  { id: "g2", name: "Mobile" },
];

function search(scope: string | null, groupId: string | null, sections: Parameters<typeof scopeListsGroupChat>[2]) {
  const listed = (c: Chat) => scopeListsGroupChat(c, groups, sections);
  return renderHook(() => useChatSearch(scope, "needle", true, { groupId, listed }), { wrapper });
}

const ids = (hits: { chatId: string }[]) => hits.map((h) => h.chatId);

describe("useChatSearch in a group's lens", () => {
  it("finds the group's chats on any primary beside the members' chats, newest first, each once", async () => {
    const scope = chatListScope(["p1", "p2"]);
    const { result } = search(scope, "g1", { mode: "many", projectIds: ["p1", "p2"], lensGroupId: "g1" });
    await waitFor(() => expect(ids(result.current.results)).toEqual([g2OnP2.id, g1OnOutside.id, g1OnP1.id, plainP1.id]));
    // Compatible single-project reads, separate from the group search.
    expect(requests.map((r) => ({ project: r.projectId, group: r.projectGroupId ?? "" }))).toEqual([
      { project: "p1", group: "" },
      { project: "p2", group: "" },
      { project: "", group: "g1" },
    ]);
    // Another group's chat on a member is listed in the lens (as the sidebar has it); one off the members is not.
    expect(ids(result.current.results)).not.toContain(g2OnOutside.id);
  });

  it("a server that ignores both new filters never shows unrelated ordinary chats in a lens", async () => {
    oldServer = true;
    const { result } = search(chatListScope(["p1", "p2"]), "g1", { mode: "many", projectIds: ["p1", "p2"], lensGroupId: "g1" });
    await waitFor(() => expect(ids(result.current.results)).toEqual([g2OnP2.id, g1OnOutside.id, g1OnP1.id, plainP1.id]));
    expect(ids(result.current.results)).not.toContain(plainOutside.id);
  });

  it("a lens with no members yet searches the group alone, never every project", async () => {
    const { result } = search(EMPTY_CHAT_SCOPE, "g1", { mode: "many", projectIds: [], lensGroupId: "g1" });
    await waitFor(() => expect(ids(result.current.results)).toEqual([g1OnOutside.id, g1OnP1.id]));
    expect(requests.map((r) => r.projectGroupId)).toEqual(["g1"]);
  });
});

describe("useChatSearch project scope compatibility", () => {
  it("finds selected projects even when unrelated hits would consume the old server's limit", async () => {
    oldServer = true;
    saturated = true;
    const { result } = renderHook(() => useChatSearch(chatListScope(["p1", "p2"]), "needle"), { wrapper });
    await waitFor(() => expect(ids(result.current.results)).toEqual([g2OnP2.id, g1OnP1.id, plainP1.id]));
    expect(requests.map((r) => r.projectId)).toEqual(["p1", "p2"]);
  });

  it("keeps null's all-projects semantics on an old server", async () => {
    oldServer = true;
    const { result } = renderHook(() => useChatSearch(null, "needle"), { wrapper });
    await waitFor(() => expect(ids(result.current.results)).toEqual([...everyChat].reverse().map((c) => c.id)));
  });
});

describe("useChatSearch in one project's scope", () => {
  it("leaves out a group chat whose primary is the project, as the list does", async () => {
    const { result } = search("p1", null, { mode: "one" });
    await waitFor(() => expect(ids(result.current.results)).toEqual([plainP1.id]));
    expect(requests).toHaveLength(1);
    expect(requests[0]).toMatchObject({ projectId: "p1", projectIds: [] });
  });

  it("a group the viewer does not see leaves its chats under their primary", async () => {
    const { result } = renderHook(
      () => useChatSearch("p1", "needle", true, { listed: (c: Chat) => scopeListsGroupChat(c, [], { mode: "one" }) }),
      { wrapper },
    );
    await waitFor(() => expect(ids(result.current.results)).toEqual([g1OnP1.id, plainP1.id]));
  });
});
