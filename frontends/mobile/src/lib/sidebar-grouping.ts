import { compareChats, sortChats, type ChatSortOption } from "@reliantlabs/app-core";
import { groupWorkspaceChats } from "@reliantlabs/app-core/chat-grouping";
import {
  activityNeedsAttention,
  isWorkspaceClosed,
  mainWorkspaceOf,
  workspaceOfChat,
} from "@reliantlabs/app-core/chat-visibility";
import {
  splitGroupChats,
  type GroupSectionScope,
  type SectionGroup,
} from "@reliantlabs/app-core/project-group-chats";
import type { Chat } from "../gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";

const needsAttention = (chat: Chat) => activityNeedsAttention(chat.activity, chat.unread);

/** Group only the chats already in the native list; never hide a chat on missing data. */
export function sidebarGroups(
  chats: readonly Chat[],
  mainWorktrees?: readonly WorktreeSummary[],
  {
    sortOrder = "newest_first",
    groups,
    scope = { mode: "all" },
    pinned,
  }: {
    sortOrder?: ChatSortOption;
    /** The project groups the person sees; undefined while loading. */
    groups?: readonly SectionGroup[];
    scope?: GroupSectionScope;
    /** Projects the person pinned on web: listed first, as there. */
    pinned?: ReadonlySet<string>;
  } = {},
) {
  const generalChats: Chat[] = [];
  const ofProjects: Chat[] = [];
  for (const chat of chats) (chat.generalChat ? generalChats : ofProjects).push(chat);
  const { sections, rest } = splitGroupChats(ofProjects, groups, scope, {
    sortOrder,
    needsAttention,
  });
  const byProject = new Map<string, Chat[]>();
  for (const chat of rest) {
    const id = chat.projectId || "";
    const projectChats = byProject.get(id) ?? [];
    projectChats.push(chat);
    byProject.set(id, projectChats);
  }
  const projects = [...byProject].map(([id, projectChats]) => {
    const main = mainWorkspaceOf(id, mainWorktrees);
    const workspaces = groupWorkspaceChats(
      id,
      projectChats,
      (chat) => workspaceOfChat(chat, mainWorktrees),
      main,
      isWorkspaceClosed(main),
      sortOrder,
      needsAttention,
    );
    return {
      id,
      // A chat with no workspace is listed under its project alone. One whose
      // workspace cannot be found still says so.
      workspaces: workspaces.map((group) => ({
        ...group,
        labelled: group.worktreeId !== `no-worktree:${id}`,
      })),
      chats: workspaces.flatMap((group) => group.chats),
    };
  });
  projects.sort((a, b) => {
    const pins = Number(!!pinned?.has(b.id)) - Number(!!pinned?.has(a.id));
    if (pins) return pins;
    if (!a.chats.length) return b.chats.length ? 1 : 0;
    if (!b.chats.length) return -1;
    return compareChats(a.chats[0], b.chats[0], sortOrder, needsAttention);
  });
  return {
    generalChats: sortChats(generalChats, sortOrder, needsAttention),
    groupSections: sections,
    projects,
  };
}
