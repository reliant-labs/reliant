// @vitest-environment node
import { describe, expect, it } from "vitest";

import { WorktreeStatus, type WorktreeSummary } from "../../gen/reliant/v1/worktree_pb";
import {
  ACTIVE_PROJECT_WINDOW_DAYS,
  activeWorkspaceChats,
  chatGroupOf,
  groupByProject,
  groupByWorkspace,
  isProjectHiddenFromSidebar,
  isRecentlyActive,
  listProjectGroups,
  needsYouCounts,
  scopeListsGroupChat,
  splitGroupChats,
  type GroupableChat,
  type GroupScopedChat,
  type ProjectListing,
} from "../sidebarGroups";

const main = (projectId: string): WorktreeSummary =>
  ({
    id: `main-${projectId}`,
    name: "main",
    branch: "main",
    path: `/p/${projectId}`,
    isMain: true,
    status: WorktreeStatus.ACTIVE,
    projectId,
  }) as WorktreeSummary;

const feature = (projectId: string, id: string, status = WorktreeStatus.ACTIVE): WorktreeSummary =>
  ({
    id,
    name: id,
    branch: `feat/${id}`,
    path: `/w/${id}`,
    isMain: false,
    status,
    projectId,
  }) as WorktreeSummary;

let seq = 0;
function chat(projectId: string, worktree?: WorktreeSummary, lastMessageAt = "2025-01-01T00:00:00Z"): GroupableChat {
  seq += 1;
  return {
    id: `c${seq}`,
    projectId,
    worktreeId: worktree?.id,
    worktree,
    createdAt: lastMessageAt,
    lastMessageAt,
  };
}

const options = { sortOrder: "recent_activity" as const, needsAttention: () => false };

describe("groupByWorkspace", () => {
  it("groups one project's chats by workspace and keeps its main workspace even with no chats", () => {
    const f = feature("a", "f1");
    const onFeature = chat("a", f);
    const groups = groupByWorkspace("a", [onFeature], [main("a"), main("b")], options);
    expect(groups.map((g) => g.worktreeId)).toEqual(["main-a", "f1"]);
    expect(groups[0]!.chats).toEqual([]);
    expect(groups[1]!.chats).toEqual([onFeature]);
    expect(groups.every((g) => g.projectId === "a")).toBe(true);
  });

  it("puts a chat with no worktree in its own project's main workspace", () => {
    const noWorktree = chat("a");
    const groups = groupByWorkspace("a", [noWorktree], [main("b"), main("a")], options);
    expect(groups).toHaveLength(1);
    expect(groups[0]!.worktreeId).toBe("main-a");
    expect(groups[0]!.chats).toEqual([noWorktree]);
  });
});

describe("groupByProject", () => {
  const projects = [
    { id: "a", name: "Alpha", last_active: "2025-01-01T00:00:00Z" },
    { id: "b", name: "Beta", last_active: "2025-03-01T00:00:00Z" },
    { id: "c", name: "Gamma", last_active: "2025-02-01T00:00:00Z" },
  ];

  it("gives every project a section, ranks those with chats by their leading chat, then the rest by recency", () => {
    const older = chat("a", undefined, "2025-01-02T00:00:00Z");
    const newer = chat("c", feature("c", "fc"), "2025-01-05T00:00:00Z");
    const groups = groupByProject([older, newer], [main("a"), main("b"), main("c")], projects, options);

    expect(groups.map((g) => g.projectName)).toEqual(["Gamma", "Alpha", "Beta"]);
    expect(groups[0]!.chats).toEqual([newer]);
    expect(groups[1]!.chats).toEqual([older]);
    // A project with no chats still lists its main workspace, so a chat can start there.
    expect(groups[2]!.chats).toEqual([]);
    expect(groups[2]!.workspaces.map((w) => w.worktreeId)).toEqual(["main-b"]);
  });

  it("keeps a chat whose project is not loaded yet, under a fallback name", () => {
    const stray = chat("z");
    const groups = groupByProject([stray], [], projects, { ...options, fallbackName: "Loading…" });
    const strayGroup = groups.find((g) => g.projectId === "z");
    expect(strayGroup?.projectName).toBe("Loading…");
    expect(strayGroup?.chats).toEqual([stray]);
  });
});

describe("activeWorkspaceChats", () => {
  it("drops chats on a closed workspace but keeps one whose workspace row is gone", () => {
    const done = chat("a", feature("a", "done", WorktreeStatus.COMPLETED));
    const live = chat("a", feature("a", "live"));
    const orphan = { ...chat("a"), worktreeId: "gone" };
    expect(activeWorkspaceChats([done, live, orphan], [main("a")])).toEqual([live, orphan]);
  });
});

describe("listProjectGroups", () => {
  const NOW = Date.parse("2025-06-30T12:00:00Z");
  const daysAgo = (days: number) => new Date(NOW - days * 24 * 60 * 60 * 1000).toISOString();
  const listing = (over: Partial<ProjectListing> = {}): ProjectListing => ({
    pinned: new Set(),
    hidden: new Set(),
    showAll: false,
    now: NOW,
    ...over,
  });
  // chatty: has a chat. recent: no chat, used 3 days ago. stale: no chat, used
  // 40 days ago. never: no chat, never used (an auto-created my-project).
  const projects = [
    { id: "chatty", name: "Chatty", last_active: daysAgo(90) },
    { id: "recent", name: "Recent", last_active: daysAgo(3) },
    { id: "stale", name: "Stale", last_active: daysAgo(40) },
    { id: "never", name: "Never" },
  ];
  const groupsWith = (...chats: GroupableChat[]) =>
    groupByProject(chats, [main("chatty")], projects, options);
  const ids = (groups: readonly { projectId: string }[]) => groups.map((g) => g.projectId);

  it("lists projects with chats or recent use, and folds the rest", () => {
    const result = listProjectGroups(groupsWith(chat("chatty", main("chatty"))), projects, listing());
    expect(ids(result.listed)).toEqual(["chatty", "recent"]);
    expect(ids(result.folded)).toEqual(["stale", "never"]);
    expect(result.hiddenCount).toBe(0);
  });

  it("draws the recent-use line at ACTIVE_PROJECT_WINDOW_DAYS", () => {
    expect(isRecentlyActive(daysAgo(ACTIVE_PROJECT_WINDOW_DAYS), NOW)).toBe(true);
    expect(isRecentlyActive(daysAgo(ACTIVE_PROJECT_WINDOW_DAYS + 1), NOW)).toBe(false);
    expect(isRecentlyActive(undefined, NOW)).toBe(false);
    expect(isRecentlyActive("not a time", NOW)).toBe(false);
  });

  it("always lists a pinned project, first", () => {
    const result = listProjectGroups(
      groupsWith(chat("chatty", main("chatty"))),
      projects,
      listing({ pinned: new Set(["never"]) }),
    );
    expect(ids(result.listed)).toEqual(["never", "chatty", "recent"]);
    expect(ids(result.folded)).toEqual(["stale"]);
  });

  it("leaves a hidden project out, chats and all", () => {
    const result = listProjectGroups(
      groupsWith(chat("chatty", main("chatty"))),
      projects,
      listing({ hidden: new Set(["chatty", "stale"]) }),
    );
    expect(ids(result.listed)).toEqual(["recent"]);
    expect(ids(result.folded)).toEqual(["never"]);
    expect(result.hiddenCount).toBe(2);
    expect(isProjectHiddenFromSidebar("chatty", listing({ hidden: new Set(["chatty"]) }))).toBe(true);
  });

  it("never hides or folds the current project", () => {
    const result = listProjectGroups(
      groupsWith(),
      projects,
      listing({ hidden: new Set(["stale"]), currentProjectId: "stale" }),
    );
    expect(ids(result.listed)).toContain("stale");
    expect(result.hiddenCount).toBe(0);
    expect(isProjectHiddenFromSidebar("stale", listing({ hidden: new Set(["stale"]), currentProjectId: "stale" }))).toBe(
      false,
    );
    // Not hidden, just stale: the current project is listed rather than folded.
    expect(ids(listProjectGroups(groupsWith(), projects, listing({ currentProjectId: "never" })).listed)).toContain(
      "never",
    );
  });

  it("with show-all lists every project, hidden ones included, and folds none", () => {
    const result = listProjectGroups(
      groupsWith(chat("chatty", main("chatty"))),
      projects,
      listing({ showAll: true, hidden: new Set(["chatty"]), pinned: new Set(["stale"]) }),
    );
    expect(ids(result.listed)).toEqual(["stale", "chatty", "recent", "never"]);
    expect(result.folded).toEqual([]);
    expect(result.hiddenCount).toBe(0);
    expect(isProjectHiddenFromSidebar("chatty", listing({ showAll: true, hidden: new Set(["chatty"]) }))).toBe(false);
  });

  it("lists a chat's project that is not loaded yet", () => {
    const result = listProjectGroups(groupsWith(chat("unloaded")), projects, listing());
    expect(ids(result.listed)).toContain("unloaded");
  });
});

describe("splitGroupChats: a group chat lives under its group", () => {
  const groups = [
    { id: "g1", name: "Platform" },
    { id: "g2", name: "Mobile" },
  ];
  const at = (minute: number) => `2025-01-01T00:${String(minute).padStart(2, "0")}:00Z`;
  const onGroup = (projectId: string, projectGroupId: string, minute: number): GroupScopedChat => ({
    ...chat(projectId, undefined, at(minute)),
    projectGroupId,
  });
  const plainA = chat("a", undefined, at(1));
  const g1OnA = onGroup("a", "g1", 2);
  const g1OnB = onGroup("b", "g1", 5);
  const g2OnC = onGroup("c", "g2", 9);
  const gone = onGroup("a", "deleted", 7);
  const all: GroupScopedChat[] = [plainA, g1OnA, g1OnB, g2OnC, gone];
  const sectionIds = (split: ReturnType<typeof splitGroupChats<GroupScopedChat>>) =>
    split.sections.map((section) => [section.groupName, section.chats.map((c) => c.id)]);

  it("lists every seen group's chats in their own section across all projects, newest section first", () => {
    const split = splitGroupChats(all, groups, { mode: "all" }, options);
    expect(sectionIds(split)).toEqual([
      ["Mobile", [g2OnC.id]],
      ["Platform", [g1OnB.id, g1OnA.id]],
    ]);
    expect(split.rest).toEqual([plainA, gone]);
  });

  it("leaves group chats out of one project's list", () => {
    const split = splitGroupChats(all, groups, { mode: "one" }, options);
    expect(split.sections).toEqual([]);
    expect(split.rest).toEqual([plainA, gone]);
  });

  it("in a group's lens lists the lens's group first, whatever the primary, and other groups' only on a listed project", () => {
    const split = splitGroupChats(all, groups, { mode: "many", projectIds: ["a", "c"], lensGroupId: "g1" }, options);
    expect(sectionIds(split)).toEqual([
      ["Platform", [g1OnB.id, g1OnA.id]],
      ["Mobile", [g2OnC.id]],
    ]);
    const several = splitGroupChats(all, groups, { mode: "many", projectIds: ["a"] }, options);
    expect(sectionIds(several)).toEqual([["Platform", [g1OnA.id]]]);
  });

  it("a group not seen (deleted, not shared, or still loading) leaves its chats under their project", () => {
    expect(chatGroupOf(gone, groups)).toBeNull();
    expect(chatGroupOf(g1OnA, undefined)).toBeNull();
    expect(splitGroupChats(all, undefined, { mode: "all" }, options).rest).toEqual(all);
  });

  it("scopeListsGroupChat is the split's rule for one chat, a chat of no seen group always listed", () => {
    const scopes = [
      { mode: "all" as const },
      { mode: "one" as const },
      { mode: "many" as const, projectIds: ["a", "c"], lensGroupId: "g1" },
      { mode: "many" as const, projectIds: ["a"] },
    ];
    for (const scope of scopes) {
      const split = splitGroupChats(all, groups, scope, options);
      const listed = new Set([...split.sections.flatMap((section) => section.chats), ...split.rest].map((c) => c.id));
      for (const c of all) expect(scopeListsGroupChat(c, groups, scope), `${c.id} in ${JSON.stringify(scope)}`).toBe(listed.has(c.id));
    }
    expect(scopeListsGroupChat(g1OnA, undefined, { mode: "one" })).toBe(true);
  });
});

describe("needsYouCounts: a group chat counts toward its group", () => {
  const groups = [{ id: "g1", name: "Platform" }];
  const waiting = (projectId: string, projectGroupId?: string): GroupScopedChat => ({ ...chat(projectId), projectGroupId });

  it("counts a seen group's chats toward the group, never their primary, and any other chat toward its project", () => {
    const chats = [waiting("a", "g1"), waiting("b", "g1"), waiting("a"), waiting("a", "deleted"), waiting("c")];
    const quiet = chats[4]!;
    const counts = needsYouCounts(chats, groups, (c) => c !== quiet);
    expect([...counts.byGroup]).toEqual([["g1", 2]]);
    expect([...counts.byProject]).toEqual([["a", 2]]);
  });

  it("counts every chat toward its project while the groups load", () => {
    const counts = needsYouCounts([waiting("a", "g1")], undefined, () => true);
    expect([...counts.byProject]).toEqual([["a", 1]]);
    expect(counts.byGroup.size).toBe(0);
  });
});
