import { compareChatGroups, sortChats, type ChatOrderFields, type ChatSortOption, type NeedsAttention } from "./chat-list-order";

export interface GroupableWorkspace {
  id: string;
  name: string;
  branch: string;
  isMain: boolean;
  deletedAt?: string;
}

export interface WorkspaceChat extends ChatOrderFields {
  worktreeId?: string;
}

export interface WorkspaceGroup<T> {
  worktreeId: string;
  worktreeName: string;
  worktreeBranch: string;
  projectId: string;
  chats: T[];
  isMain: boolean;
}

/** Group one project's chats using the workspace summaries the caller has. */
export function groupWorkspaceChats<T extends WorkspaceChat, W extends GroupableWorkspace>(
  projectId: string,
  chats: readonly T[],
  workspaceOf: (chat: T) => W | undefined,
  main: W | undefined,
  mainClosed: boolean,
  sortOrder: ChatSortOption,
  needsAttention: NeedsAttention<T>,
): WorkspaceGroup<T>[] {
  const groups = new Map<string, WorkspaceGroup<T>>();
  for (const chat of chats) {
    const workspace = workspaceOf(chat);
    const id = workspace?.id ?? (chat.worktreeId || `no-worktree:${projectId}`);
    let group = groups.get(id);
    if (!group) {
      group = { worktreeId: id, worktreeName: workspace?.name ?? "Unknown workspace", worktreeBranch: workspace?.branch ?? "Unknown workspace", projectId, chats: [], isMain: workspace?.isMain ?? false };
      groups.set(id, group);
    }
    group.chats.push(chat);
  }
  for (const group of groups.values()) group.chats = sortChats(group.chats, sortOrder, needsAttention);
  if (main && !main.deletedAt && !mainClosed && !groups.has(main.id)) {
    groups.set(main.id, { worktreeId: main.id, worktreeName: main.name, worktreeBranch: main.branch, projectId, chats: [], isMain: true });
  }
  return [...groups.values()].sort((a, b) => {
    if (a.isMain && a.chats.length === 0) return -1;
    if (b.isMain && b.chats.length === 0) return 1;
    if (a.chats.length === 0 && b.chats.length > 0) return 1;
    if (b.chats.length === 0 && a.chats.length > 0) return -1;
    if (a.chats.length === 0 && b.chats.length === 0) return a.worktreeId.localeCompare(b.worktreeId);
    return compareChatGroups(a.chats, b.chats, sortOrder, needsAttention);
  });
}
