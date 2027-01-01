/**
 * Open a chat: show it, and bring the workspace it lives in along.
 *
 * Opening used to resolve the chat's worktree (a GetWorktree RPC when the
 * store does not hold it), switch the worktree context, and only then select
 * the chat. The chat stream subscribes inside selectChat, so every open of a
 * branch chat paid that RPC before the transcript's stream could even start.
 *
 * The chat does not need the worktree to load: its messages, detail and
 * stream are keyed by chat id. So selection goes first and starts the
 * subscribe immediately, while the worktree resolves and the context switches
 * beside it. What does depend on the worktree context waits for it:
 *
 *  - recording the chat as the worktree's active chat and in its recency
 *    queue (chatStore.persistActiveChat) — both are stored under the CURRENT
 *    worktree, which must already be the chat's;
 *  - navigateToChat — switchWorktreeContext restores the target worktree's
 *    stored queue over the live one, so a queue entry added before the switch
 *    would be overwritten by it.
 */

import type { Chat } from "../api/client";
import type { ChatOpenEntry } from "./chatOpenInteraction";
import { useChatNavigationStore } from "../store/chatNavigationStore";
import { useChatStore } from "../store/chatStore";
import { useProjectStore } from "../store/projectStore";
import { resolveWorktree } from "../hooks/worktree-queries";
import { useWorktreeStore } from "../store/worktreeStore";
import { fetchProjects, getCachedProjects, type Project } from "../hooks/project-queries";

export class ChatProjectUnavailableError extends Error {
  constructor() {
    super("That chat's project is no longer available.");
    this.name = "ChatProjectUnavailableError";
  }
}

export async function findProject(projectId: string): Promise<Project | undefined> {
  return getCachedProjects().find((p) => p.id === projectId) ??
    (await fetchProjects()).find((p) => p.id === projectId);
}

export interface OpenChatOptions {
  /** Also move the chat to the front of the navigation queue (a sidebar click). */
  navigate?: boolean;
  /** Continue an intent that began before resolving the chat (notifications). */
  isCurrent?: () => boolean;
  /** Where the open came from, for its chat.open interaction (default "switch"). */
  openEntry?: ChatOpenEntry;
}

// Identity alone is insufficient when A is opened again before an older A
// finishes. Only the newest open may commit selection-dependent state.
let openEpoch = 0;

/** A new-chat intent supersedes pending chat opens too (including A → B → A). */
export function beginWorkspaceOpen(): () => boolean {
  const epoch = ++openEpoch;
  return () => epoch === openEpoch;
}

/**
 * A fence that yields to, but never supersedes, an open: true until the next
 * {@link beginWorkspaceOpen}. For background defaults (select main when nothing
 * is selected) that run beside a user's open. Beginning an epoch there cancels
 * the open in flight: a chat header resolving main mid-click left the sidebar
 * on the old workspace until the chat was clicked again.
 */
export function observeWorkspaceOpen(): () => boolean {
  const epoch = openEpoch;
  return () => epoch === openEpoch;
}

// Opens still running, each with the intent it belongs to.
const runningOpens = new Set<{ epoch: number; done: Promise<void> }>();

/**
 * Count `open` as in flight until it settles. Call it with the promise of the
 * open just started, so its intent is the current one.
 */
export function trackWorkspaceOpen<T>(open: Promise<T>): Promise<T> {
  let settle = () => {};
  const entry = { epoch: openEpoch, done: new Promise<void>((resolve) => { settle = resolve; }) };
  runningOpens.add(entry);
  return open.finally(() => {
    runningOpens.delete(entry);
    settle();
  });
}

/**
 * The opens that can still move the context: running, and not superseded. A
 * background default waits for them. An open under way compares the context
 * project with the one it read, and gives up if a default moved it meanwhile.
 */
export function pendingWorkspaceOpens(): Promise<void>[] {
  return [...runningOpens].filter((open) => open.epoch === openEpoch).map((open) => open.done);
}

/**
 * Resolves once the chat is selected AND its worktree context is current and
 * recorded. Selection itself happens before the first await.
 */
export function openChatInWorkspace(chat: Chat, options: OpenChatOptions = {}): Promise<void> {
  return trackWorkspaceOpen(showChatInWorkspace(chat, options));
}

async function showChatInWorkspace(chat: Chat, options: OpenChatOptions): Promise<void> {
  const isLatest = options.isCurrent ?? beginWorkspaceOpen();
  if (!isLatest()) return;
  let projectId = useProjectStore.getState().currentProject?.id;
  // Selection starts the chat stream immediately, even while its project row
  // is loading. Persistence waits for the matching project/workspace below.
  useChatStore.getState().selectChat(chat, { deferPersist: true, openEntry: options.openEntry });
  // The backing row is deliberately absent from the project picker. A regular
  // chat also must not overwrite the active chat or queue of a real workspace.
  if (chat.generalChat) return;

  // Pass the fence into the switch too: it must recheck after its own import,
  // BEFORE it writes viewer, navigation or workspace routing state.
  const isCurrent = () =>
    isLatest() &&
    useChatStore.getState().activeChatId === chat.id &&
    useProjectStore.getState().currentProject?.id === projectId;

  if (chat.projectId && chat.projectId !== projectId) {
    const project = await findProject(chat.projectId);
    if (!isCurrent()) return;
    if (!project) throw new ChatProjectUnavailableError();
    // selectProject commits synchronously in this mode, without restoring a
    // remembered chat/worktree over this open or starting unfenced async work.
    const selected = useProjectStore.getState().selectProject(project, {
      opensChat: true,
      restoreWorkspace: false,
      isCurrent: isLatest,
    });
    projectId = project.id;
    await selected;
    if (!isCurrent()) return;
  }

  if (projectId) {
    const worktrees = useWorktreeStore.getState();
    if (chat.worktreeId) {
      const worktree = await resolveWorktree(chat.worktreeId);
      if (!isCurrent()) return;
      if (worktree) {
        await worktrees.switchWorktreeContext(projectId, worktree, { isCurrent });
      }
    } else {
      await worktrees.switchWorktreeContext(projectId, null, { isCurrent });
    }
  }

  if (!isCurrent()) return;
  useChatStore.getState().persistActiveChat(chat.id);
  if (options.navigate) {
    useChatNavigationStore.getState().navigateToChat(chat.id);
  }
}

/**
 * Follow the open chat into the workspace it was bound to while open: a group
 * chat whose primary project got its branch workspace mid-run (the server
 * announces it as a CHAT_CONFIG_CHANGED carrying `worktree_id`). The worktree
 * context switches with it, so the file tree and the workspace views are the
 * chat's own, and the chat stays open, recorded as that workspace's active
 * chat. A user's open since (another chat, another project) wins: nothing
 * moves then. Resolves once the context is current, or when nothing moves.
 */
export async function followOpenChatWorkspace(chatId: string, worktreeId: string): Promise<void> {
  const projectId = useProjectStore.getState().currentProject?.id;
  if (!projectId || useWorktreeStore.getState().currentWorktreeId === worktreeId) return;
  const yieldToOpen = observeWorkspaceOpen();
  const isCurrent = () =>
    yieldToOpen() &&
    useChatStore.getState().activeChatId === chatId &&
    useProjectStore.getState().currentProject?.id === projectId;
  if (!isCurrent()) return;
  const worktree = await resolveWorktree(worktreeId);
  if (!worktree || !isCurrent()) return;
  // Another project's workspace is not this context's to show.
  if (worktree.project_id && worktree.project_id !== projectId) return;
  await useWorktreeStore.getState().switchWorktreeContext(projectId, worktree, { isCurrent });
  if (!isCurrent()) return;
  useChatStore.getState().persistActiveChat(chatId);
}
