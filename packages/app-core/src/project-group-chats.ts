/**
 * Project groups in a chat list: a chat started on a group is listed under the
 * group, never under its primary project. Web and native both ask these.
 */
import { compareChatGroups, sortChats, type ChatOrderFields, type ChatSortOption, type NeedsAttention } from "./chat-list-order";

interface GroupOptions<T> {
  sortOrder: ChatSortOption;
  needsAttention: NeedsAttention<T>;
}

/** A chat that may have been started on a project group (Chat.project_group_id). */
export interface GroupScopedChat extends ChatOrderFields {
  projectId: string;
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
