/**
 * Which chats a chat list holds, and which of them are waiting on the person.
 * The web sidebar and keyboard navigation, and the native chat list, all ask
 * these; each supplies its own objects (generated types differ per app).
 */

/** WorktreeStatus values (worktree.proto) of a workspace whose work is done. */
export const WORKSPACE_STATUS = { COMPLETED: 2, ABANDONED: 3 } as const;

/** The ChatActivity values (chat.proto) these rules name. */
export const CHAT_ACTIVITY = { IDLE: 0, AWAITING_INPUT: 2, ERROR: 3, PAUSED: 4 } as const;

/** The chat fields that name its workspace. */
export interface WorkspaceBoundChat<W> {
  generalChat?: boolean;
  projectId?: string;
  worktreeId?: string;
  worktree?: W;
}

/**
 * The main workspace of a project, from the main workspaces a chat list
 * carries (one per project in its scope).
 */
export function mainWorkspaceOf<W extends { projectId: string }>(
  projectId: string | undefined,
  mainWorktrees: readonly W[] | undefined,
): W | undefined {
  if (!projectId || !mainWorktrees) return undefined;
  return mainWorktrees.find((w) => w.projectId === projectId);
}

/**
 * The workspace a chat belongs to. A chat with no worktree_id runs in its
 * project's main workspace. Undefined only when the server named a worktree it
 * could not find (its row is gone) — callers keep the chat and group it under
 * an "Unknown workspace" fallback rather than hiding it.
 */
export function workspaceOfChat<W extends { projectId: string }>(
  chat: WorkspaceBoundChat<W>,
  mainWorktrees: readonly W[] | undefined,
): W | undefined {
  if (chat.worktree) return chat.worktree;
  if (!chat.worktreeId) return mainWorkspaceOf(chat.projectId, mainWorktrees);
  return undefined;
}

/** A workspace whose work is done: its chats are not listed as active. */
export function isWorkspaceClosed(workspace: { status?: number } | undefined): boolean {
  return (
    workspace?.status === WORKSPACE_STATUS.COMPLETED ||
    workspace?.status === WORKSPACE_STATUS.ABANDONED
  );
}

/**
 * The chats that are listed as active: a chat on a closed (completed or
 * abandoned) workspace is not. A workspace the server could not find says
 * nothing about the chat, so it stays, and so does a general chat: the
 * workspace behind it is not one the person knows of.
 */
export function activeWorkspaceChats<
  W extends { projectId: string; status?: number },
  T extends WorkspaceBoundChat<W>,
>(chats: readonly T[], mainWorktrees: readonly W[] | undefined): T[] {
  return chats.filter(
    (chat) => chat.generalChat || !isWorkspaceClosed(workspaceOfChat<W>(chat, mainWorktrees)),
  );
}

/** What decides whether a project's chats are left out of a list of every project. */
export interface HiddenProjectListing {
  hidden: ReadonlySet<string>;
  /** List every project, hidden ones included. */
  showAll: boolean;
  /** The project the person is working in: never hidden. */
  currentProjectId?: string;
}

/**
 * Whether a list across projects leaves `projectId` out, chats and all. The
 * current project never is, and show-all lists every project. A list of the
 * projects the person picked does not ask.
 */
export function isProjectHiddenFromSidebar(
  projectId: string,
  listing: HiddenProjectListing,
): boolean {
  return !listing.showAll && listing.hidden.has(projectId) && projectId !== listing.currentProjectId;
}

/**
 * Whether a chat wants the person: it waits on a question or approval they can
 * answer, it failed and needs a decision, or it has said something they have
 * not read. Agents still running elsewhere in the chat do not change it.
 */
export function activityNeedsAttention(activity: number, unread: boolean): boolean {
  return (
    activity === CHAT_ACTIVITY.AWAITING_INPUT || activity === CHAT_ACTIVITY.ERROR || unread
  );
}

/**
 * Whether the "Active" filter lists a chat: it is running (waiting on a machine
 * or a usage limit included), waiting on the person, failed, or unread. Only a
 * finished or paused chat that has been read is left out.
 */
export function isChatActive(activity: number, unread: boolean): boolean {
  return unread || (activity !== CHAT_ACTIVITY.IDLE && activity !== CHAT_ACTIVITY.PAUSED);
}
