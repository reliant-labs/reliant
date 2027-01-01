import { compareChats, sortChats } from "@reliantlabs/app-core";
import { groupWorkspaceChats } from "@reliantlabs/app-core/chat-grouping";
import type { Chat } from "../gen/reliant/v1/chat_pb";
import { WorktreeStatus, type WorktreeSummary } from "../gen/reliant/v1/worktree_pb";

const sortOrder = "newest_first";
const needsAttention = () => false;

/** Group only the chats already in the native list; never hide a chat on missing data. */
export function sidebarGroups(chats: readonly Chat[], mainWorktrees?: readonly WorktreeSummary[]) {
  const generalChats: Chat[] = [];
  const byProject = new Map<string, Chat[]>();
  for (const chat of chats) {
    if (chat.generalChat) {
      generalChats.push(chat);
      continue;
    }
    const id = chat.projectId || "";
    const projectChats = byProject.get(id) ?? [];
    projectChats.push(chat);
    byProject.set(id, projectChats);
  }
  const projects = [...byProject].map(([id, projectChats]) => {
    const main = mainWorktrees?.find((workspace) => workspace.projectId === id);
    const workspaces = groupWorkspaceChats(
      id,
      projectChats,
      (chat) => chat.worktree ?? (!chat.worktreeId ? main : undefined),
      main,
      main?.status === WorktreeStatus.COMPLETED || main?.status === WorktreeStatus.ABANDONED,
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
    if (!a.chats.length) return b.chats.length ? 1 : 0;
    if (!b.chats.length) return -1;
    return compareChats(a.chats[0], b.chats[0], sortOrder, needsAttention);
  });
  return { generalChats: sortChats(generalChats, sortOrder, needsAttention), projects };
}
