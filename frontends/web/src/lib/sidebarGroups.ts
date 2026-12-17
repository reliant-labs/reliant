// Copyright (c) 2025 Reliant Labs

/**
 * How the chat list groups: project → workspace → chat.
 *
 * One definition shared by the desktop sidebar and the navigation store, so the
 * order keyboard next/prev walks is the order the sidebar renders. Pure: the
 * callers supply the chats (already filtered to the active ones), the main
 * workspaces the list carries, and the projects in scope.
 */

import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";
import { compareChatGroups, sortChats, type ChatOrderFields, type NeedsAttention } from "./chatListOrder";
import { isWorkspaceClosed, mainWorkspaceOf, workspaceOfChat } from "./chatWorkspace";
import type { ChatSortOption } from "../store/chatListPreferencesStore";

/** The fields of a chat grouping reads. */
export interface GroupableChat extends ChatOrderFields {
  projectId: string;
  worktreeId?: string;
  worktree?: WorktreeSummary;
}

export interface WorkspaceGroup<T extends GroupableChat> {
  worktreeId: string;
  worktreeName: string;
  worktreeBranch: string;
  projectId: string;
  chats: T[];
  isMain: boolean;
}

export interface ProjectGroup<T extends GroupableChat> {
  projectId: string;
  projectName: string;
  workspaces: WorkspaceGroup<T>[];
  /** Every chat of the project, in rendered order. */
  chats: T[];
}

/** The project fields grouping reads. */
export interface GroupableProject {
  id: string;
  name: string;
  last_active?: string;
}

interface GroupOptions<T> {
  sortOrder: ChatSortOption;
  needsAttention: NeedsAttention<T>;
}

/**
 * The chats that are listed as active: a chat on a closed (completed or
 * abandoned) workspace is not. A workspace the server could not find says
 * nothing about the chat, so it stays.
 */
export function activeWorkspaceChats<T extends GroupableChat>(
  chats: readonly T[],
  mainWorktrees: readonly WorktreeSummary[] | undefined,
): T[] {
  return chats.filter((chat) => !isWorkspaceClosed(workspaceOfChat(chat, mainWorktrees)));
}

/**
 * Group one project's chats by workspace. The project's main workspace is
 * always present (first while it has no chats), so a chat can be started there.
 */
export function groupByWorkspace<T extends GroupableChat>(
  projectId: string,
  chats: readonly T[],
  mainWorktrees: readonly WorktreeSummary[] | undefined,
  { sortOrder, needsAttention }: GroupOptions<T>,
): WorkspaceGroup<T>[] {
  const groups = new Map<string, WorkspaceGroup<T>>();
  for (const chat of chats) {
    const worktree = workspaceOfChat(chat, mainWorktrees);
    const groupId = worktree?.id ?? (chat.worktreeId || `no-worktree:${projectId}`);
    let group = groups.get(groupId);
    if (!group) {
      group = {
        worktreeId: groupId,
        worktreeName: worktree?.name ?? "Unknown workspace",
        worktreeBranch: worktree?.branch ?? "Unknown workspace",
        projectId,
        chats: [],
        isMain: worktree?.isMain ?? false,
      };
      groups.set(groupId, group);
    }
    group.chats.push(chat);
  }
  for (const group of groups.values()) {
    group.chats = sortChats([...group.chats], sortOrder, needsAttention);
  }

  const main = mainWorkspaceOf(projectId, mainWorktrees);
  if (main && !main.deletedAt && !isWorkspaceClosed(main) && !groups.has(main.id)) {
    groups.set(main.id, {
      worktreeId: main.id,
      worktreeName: main.name,
      worktreeBranch: main.branch,
      projectId,
      chats: [],
      isMain: true,
    });
  }

  // Groups rank by their leading chat under the selected sort order, so a
  // group only moves when the chat at its top moves.
  return Array.from(groups.values()).sort((a, b) => {
    if (a.isMain && a.chats.length === 0) return -1;
    if (b.isMain && b.chats.length === 0) return 1;
    if (a.chats.length === 0 && b.chats.length > 0) return 1;
    if (b.chats.length === 0 && a.chats.length > 0) return -1;
    if (a.chats.length === 0 && b.chats.length === 0) return a.worktreeId.localeCompare(b.worktreeId);
    return compareChatGroups(a.chats, b.chats, sortOrder, needsAttention);
  });
}

/**
 * Group chats by project, then workspace. Every project in `projects` gets a
 * group, chats or not, so each one can start a chat from the sidebar. Projects
 * with chats rank by their leading chat; the rest follow, most recently used
 * first. A chat whose project is not in `projects` (not loaded yet) still gets
 * a group, named by `fallbackName`.
 */
export function groupByProject<T extends GroupableChat>(
  chats: readonly T[],
  mainWorktrees: readonly WorktreeSummary[] | undefined,
  projects: readonly GroupableProject[],
  options: GroupOptions<T> & { fallbackName?: string },
): ProjectGroup<T>[] {
  const byProject = new Map<string, T[]>();
  for (const project of projects) byProject.set(project.id, []);
  for (const chat of chats) {
    const list = byProject.get(chat.projectId);
    if (list) list.push(chat);
    else byProject.set(chat.projectId, [chat]);
  }
  const names = new Map(projects.map((p) => [p.id, p.name]));
  const lastActive = new Map(projects.map((p) => [p.id, p.last_active ?? ""]));

  const groups = Array.from(byProject.entries()).map(([projectId, projectChats]): ProjectGroup<T> => {
    const workspaces = groupByWorkspace(projectId, projectChats, mainWorktrees, options);
    return {
      projectId,
      projectName: names.get(projectId) ?? options.fallbackName ?? "Project",
      workspaces,
      chats: workspaces.flatMap((w) => w.chats),
    };
  });

  return groups.sort((a, b) => {
    if (a.chats.length > 0 && b.chats.length > 0) {
      return compareChatGroups(a.chats, b.chats, options.sortOrder, options.needsAttention);
    }
    if (a.chats.length > 0) return -1;
    if (b.chats.length > 0) return 1;
    return (
      (lastActive.get(b.projectId) ?? "").localeCompare(lastActive.get(a.projectId) ?? "") ||
      a.projectName.localeCompare(b.projectName)
    );
  });
}

// ── Project groups: a group chat lives under its group ─────────────────────

/** A chat that may have been started on a project group (Chat.project_group_id). */
export interface GroupScopedChat extends GroupableChat {
  projectGroupId?: string;
}

/** What a group section reads of a project group (lib/projectGroups ScopeGroup). */
export interface SectionGroup {
  id: string;
  name: string;
}

/** One project group's chats: listed together under the group's name, above the project sections. */
export interface GroupChatSection<T extends GroupScopedChat> {
  groupId: string;
  groupName: string;
  /** In rendered order. */
  chats: T[];
}

/**
 * The project group `chat` lives under (owner, 2026-12-16): the group it was
 * started on, when the viewer sees that group. Null for a chat of one
 * project, and for one whose group was deleted or is not the viewer's to
 * see: that chat is listed under its primary project, as before groups had
 * sections. `groups` undefined (still loading) sees none.
 */
export function chatGroupOf(chat: GroupScopedChat, groups: readonly SectionGroup[] | undefined): SectionGroup | null {
  if (!chat.projectGroupId || !groups) return null;
  return groups.find((group) => group.id === chat.projectGroupId) ?? null;
}

/** Which group sections a scope lists (the shell's mode, lib/urlState/shellScope). */
export type GroupSectionScope =
  /** One project: none. A group chat is not its primary project's, so it is not listed there at all. */
  | { mode: "one" }
  /** Several: the lens's group's chats, and each other group's whose primary is one of the projects. */
  | { mode: "many"; projectIds: readonly string[]; lensGroupId?: string | null }
  /** Every project: every group's. */
  | { mode: "all" };

/** Whether `scope` lists `chat`, a chat of `group` (chatGroupOf): splitGroupChats' rule, for a list it does not split. */
export function groupChatListed(chat: GroupScopedChat, group: SectionGroup, scope: GroupSectionScope): boolean {
  return scope.mode === "all" || (scope.mode === "many" && (group.id === scope.lensGroupId || scope.projectIds.includes(chat.projectId)));
}

/**
 * Whether `scope` lists `chat` as far as its group decides: a chat of a group
 * the viewer sees by groupChatListed, any other chat always (its project
 * decides). For a list read by project that the sidebar's rule must narrow,
 * as chat search's hits are.
 */
export function scopeListsGroupChat(chat: GroupScopedChat, groups: readonly SectionGroup[] | undefined, scope: GroupSectionScope): boolean {
  const group = chatGroupOf(chat, groups);
  return !group || groupChatListed(chat, group, scope);
}

export interface SplitGroupChats<T extends GroupScopedChat> {
  /** The group sections listed: the lens's group first, then by leading chat. */
  sections: GroupChatSection<T>[];
  /** Every chat that is not a group's (listed by project, as before). */
  rest: T[];
}

/**
 * Split the chat list into project-group sections and the rest: a chat of a
 * group the viewer sees is listed in that group's section, never under its
 * primary project (Chat.project_id, kept only for v1 clients). The scope
 * decides which sections are listed; a group chat outside it is not listed
 * at all. The desktop sidebar and the navigation store both call this, so
 * keyboard next/prev walks the sections in the order they render.
 */
export function splitGroupChats<T extends GroupScopedChat>(
  chats: readonly T[],
  groups: readonly SectionGroup[] | undefined,
  scope: GroupSectionScope,
  { sortOrder, needsAttention }: GroupOptions<T>,
): SplitGroupChats<T> {
  const byGroup = new Map<string, GroupChatSection<T>>();
  const rest: T[] = [];
  for (const chat of chats) {
    const group = chatGroupOf(chat, groups);
    if (!group) {
      rest.push(chat);
      continue;
    }
    if (!groupChatListed(chat, group, scope)) continue;
    let section = byGroup.get(group.id);
    if (!section) {
      section = { groupId: group.id, groupName: group.name, chats: [] };
      byGroup.set(group.id, section);
    }
    section.chats.push(chat);
  }
  const lead = scope.mode === "many" ? scope.lensGroupId : null;
  const sections = [...byGroup.values()].map((section) => ({ ...section, chats: sortChats(section.chats, sortOrder, needsAttention) }));
  sections.sort((a, b) => {
    if (a.groupId === lead) return -1;
    if (b.groupId === lead) return 1;
    return compareChatGroups(a.chats, b.chats, sortOrder, needsAttention) || a.groupName.localeCompare(b.groupName);
  });
  return { sections, rest };
}

/** How many chats wait on the person, by the scope that lists them. */
export interface NeedsYouCounts {
  /** By project id: its chats that are no seen group's. */
  byProject: Map<string, number>;
  /** By group id: the chats started on it, whatever their primary project. */
  byGroup: Map<string, number>;
}

/**
 * The chats waiting on the person, counted where the sidebar lists them: a
 * chat of a group the viewer sees toward that group, never its primary
 * project; any other chat toward its project (chatGroupOf's fallback).
 */
export function needsYouCounts<T extends GroupScopedChat>(
  chats: readonly T[],
  groups: readonly SectionGroup[] | undefined,
  needsAttention: NeedsAttention<T>,
): NeedsYouCounts {
  const byProject = new Map<string, number>();
  const byGroup = new Map<string, number>();
  for (const chat of chats) {
    if (!needsAttention(chat)) continue;
    const group = chatGroupOf(chat, groups);
    const [counts, key] = group ? [byGroup, group.id] : [byProject, chat.projectId];
    counts.set(key, (counts.get(key) ?? 0) + 1);
  }
  return { byProject, byGroup };
}

/**
 * How long a project with no chats stays listed after it was last used
 * (projects.last_active). Older than this, it folds under "More projects".
 */
export const ACTIVE_PROJECT_WINDOW_DAYS = 14;
const ACTIVE_PROJECT_WINDOW_MS = ACTIVE_PROJECT_WINDOW_DAYS * 24 * 60 * 60 * 1000;

/** What decides which project sections the sidebar lists (lib/sidebarProjectPrefs). */
export interface ProjectListing {
  pinned: ReadonlySet<string>;
  hidden: ReadonlySet<string>;
  /** List every project, hidden ones included, and fold none. */
  showAll: boolean;
  /** The project the main pane works in: always listed, never hidden. */
  currentProjectId?: string;
  /** Now, in epoch ms. */
  now: number;
}

export interface ListedProjectGroups<T extends GroupableChat> {
  /** The sections listed: pinned ones first, then the rest in groupByProject order. */
  listed: ProjectGroup<T>[];
  /** Under "More projects": no chats, not used recently, not pinned. Empty under show-all. */
  folded: ProjectGroup<T>[];
  /** Hidden projects left out of both. Zero under show-all, which lists them. */
  hiddenCount: number;
}

/** Whether a project last used at `lastActive` (an ISO time) was used within the window. */
export function isRecentlyActive(lastActive: string | undefined, now: number): boolean {
  if (!lastActive) return false;
  const at = Date.parse(lastActive);
  return Number.isFinite(at) && now - at <= ACTIVE_PROJECT_WINDOW_MS;
}

/**
 * Whether the sidebar leaves `projectId` out, chats and all. The current
 * project never is, and show-all lists every project.
 */
export function isProjectHiddenFromSidebar(projectId: string, listing: Omit<ProjectListing, "now">): boolean {
  return !listing.showAll && listing.hidden.has(projectId) && projectId !== listing.currentProjectId;
}

/**
 * Split groupByProject's sections into what the sidebar lists and what folds
 * under "More projects". Listed: a project with chats, one used within
 * ACTIVE_PROJECT_WINDOW_DAYS, a pinned one, and the current one. Hidden
 * projects are left out (their chats too), except the current one. Show-all
 * lists every section and folds none.
 */
export function listProjectGroups<T extends GroupableChat>(
  groups: readonly ProjectGroup<T>[],
  projects: readonly GroupableProject[],
  listing: ProjectListing,
): ListedProjectGroups<T> {
  const lastActive = new Map(projects.map((p) => [p.id, p.last_active]));
  const listed: ProjectGroup<T>[] = [];
  const folded: ProjectGroup<T>[] = [];
  let hiddenCount = 0;
  for (const group of groups) {
    const id = group.projectId;
    if (isProjectHiddenFromSidebar(id, listing)) {
      hiddenCount++;
      continue;
    }
    const active =
      listing.showAll ||
      group.chats.length > 0 ||
      listing.pinned.has(id) ||
      id === listing.currentProjectId ||
      isRecentlyActive(lastActive.get(id), listing.now);
    (active ? listed : folded).push(group);
  }
  // Pinned first; Array.prototype.sort is stable, so each part keeps its order.
  listed.sort((a, b) => Number(listing.pinned.has(b.projectId)) - Number(listing.pinned.has(a.projectId)));
  return { listed, folded, hiddenCount };
}
