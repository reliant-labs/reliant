import { compareChats } from "@reliantlabs/app-core";
import { groupWorkspaceChats } from "@reliantlabs/app-core/chat-grouping";
import type { Chat } from "../gen/reliant/v1/chat_pb";
import { WorktreeStatus, type WorktreeSummary } from "../gen/reliant/v1/worktree_pb";

/** Group only the chats already in the native list; never hide a chat on missing data. */
export function sidebarProjects(chats: readonly Chat[], mainWorktrees?: readonly WorktreeSummary[]) {
  const byProject = new Map<string, Chat[]>();
  for (const chat of chats) {
    const id = chat.projectId || "";
    const projectChats = byProject.get(id) ?? [];
    projectChats.push(chat);
    byProject.set(id, projectChats);
  }
  const projects = [...byProject].map(([id, projectChats]) => {
    const main = mainWorktrees?.find((workspace) => workspace.projectId === id);
    const workspaces = groupWorkspaceChats(
      id, projectChats,
      (chat) => chat.worktree ?? (!chat.worktreeId ? main : undefined),
      main,
      main?.status === WorktreeStatus.COMPLETED || main?.status === WorktreeStatus.ABANDONED,
      "newest_first", () => false,
    );
    return { id, workspaces, chats: workspaces.flatMap((group) => group.chats) };
  });
  return projects.sort((a, b) => {
    if (!a.chats.length) return b.chats.length ? 1 : 0;
    if (!b.chats.length) return -1;
    return compareChats(a.chats[0], b.chats[0], "newest_first", () => false);
  });
}
