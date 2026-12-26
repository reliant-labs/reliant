// Copyright (c) 2025 Reliant Labs

/**
 * ChatService and ToolCallService calls the chat core makes by hand: every
 * write the stream answers (start, send, branch, pause, …) and the reads whose
 * answer the stream then maintains in place (the chat list, a chat, its
 * messages). They stay off the generated hooks for the reason in
 * research/forge-migration/16-p9-r4-wave-d-plan.md §2.2: every generated
 * ChatService mutation invalidates `chatServiceKeys.all`, and the chat core's
 * caches (`chatKeys`, `messageKeys`) are written by the stream and must never
 * be refetched over. The cache work around each call lives with its caller
 * (chatStore, chat-queries, message-queries).
 *
 * Each function is the RPC through `connectClient`, with its request built
 * and its response converted by `chat-model.ts`. The pull reads (archived,
 * search, executions, thread inputs, a mailbox) are generated reads instead:
 * chat-pull-queries.ts and its neighbours.
 */

import { beforeChatSend } from "../lib/beforeChatSend";
import { create } from "@bufbuild/protobuf";

import {
  ChatKindFilter,
  ChatService,
  ChatState,
  MessageRole,
  ProviderPolicySchema,
  type ChatErrorUpdate,
  type ChatSelection,
  type ProviderPolicy_OnLimit,
} from "../gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";
import { ToolCallService } from "../gen/reliant/v1/tool_call_pb";
import { connectClient } from "../lib/connect";
import { logger } from "../lib/logger";
import { TRANSCRIPT_TOOL_BODY_MODE } from "../lib/toolBodies";
import type { Chat, Message } from "../types/chat";
import type { BranchChatRequest, StartChatRequest, UpdateChatRequest } from "../types/api";
import {
  buildWorkflowParamsPayload,
  convertProtoChat,
  convertProtoMessage,
  replayEventToProto,
  type RunNowOptions,
  type UpdateChatOptions,
} from "./chat-model";

const client = connectClient(ChatService);
const toolCalls = connectClient(ToolCallService);

function chatOf<R extends { chat?: Parameters<typeof convertProtoChat>[0] }>(response: R): Chat {
  if (!response.chat) throw new Error("No chat in response");
  return convertProtoChat(response.chat);
}

// ── Chats ───────────────────────────────────────────────────────────────────

/**
 * A project's non-archived chats, as the sidebar lists them, with the user
 * update sequence the stream resumes from and the project's main workspace.
 * No project lists nothing.
 */
/**
 * The sidebar's chat list: one project's chats, or every project's when
 * `projectId` is undefined (the "All projects" view). `mainWorktrees` carries
 * the main workspace of each project in that scope.
 *
 * Pass the query's `signal`: a refetch that supersedes this one aborts it, and
 * the abort cancels the server's read too. Without it a cancelled fetch kept
 * running to completion on the server, so a burst of invalidations piled up
 * that many concurrent ListChats against the database.
 */
export async function listChats(
  projectId?: string,
  options: { signal?: AbortSignal; orgId?: string | null } = {},
): Promise<{
  chats: Chat[];
  lastUserUpdateSequence: number;
  mainWorktrees: WorktreeSummary[];
}> {
  const response = await client.listChats({
    projectId: projectId ?? "",
    // Phone chats are listed under Phone (listPhoneChats).
    kind: ChatKindFilter.TEXT,
    // The org the caller's cache key names (lib/orgScope); unset, the
    // transport fills the tab's org.
    ...(options.orgId ? { orgId: options.orgId } : {}),
    // ListChats is the chat list: the server returns only conversations
    // (USER-origin chats and runs the user adopted). Runs an automation,
    // an agent or the CLI started live in Runs; one waiting on the user
    // surfaces in the Inbox. Filtering server-side is what stops a busy
    // automation from filling the page and pushing real conversations out
    // of it. A run is still reachable by id (GetChat) — see resolveChat in
    // hooks/chat-queries.ts.
    // Across every project a page has to hold more than one project's worth.
    ...(projectId ? {} : { limit: ALL_PROJECTS_CHAT_LIMIT }),
  }, { signal: options.signal });
  return {
    chats: response.chats.map(convertProtoChat),
    lastUserUpdateSequence: Number(response.lastUserUpdateSequence),
    mainWorktrees: response.mainWorktrees,
  };
}

/**
 * The sidebar's chat list of several projects (the chat filter): ListChats'
 * `project_ids`, the union of those projects, as long as the all-projects
 * list. The server applies the union before its limit (#3008), so the page
 * is the chosen projects' most recent chats. No fallback for a server
 * without the field: the web ships with one that has it. The narrowing below
 * only guarantees the list never shows a chat of a project not chosen.
 */
export async function listChatsOfProjects(
  projectIds: readonly string[],
  options: { signal?: AbortSignal; orgId?: string | null } = {},
): Promise<{
  chats: Chat[];
  lastUserUpdateSequence: number;
  mainWorktrees: WorktreeSummary[];
}> {
  const chosen = new Set(projectIds);
  const response = await client.listChats(
    {
      projectIds: [...projectIds],
      kind: ChatKindFilter.TEXT,
      ...(options.orgId ? { orgId: options.orgId } : {}),
      limit: ALL_PROJECTS_CHAT_LIMIT,
    },
    { signal: options.signal },
  );
  return {
    chats: response.chats.map(convertProtoChat).filter((chat) => chosen.has(chat.projectId)),
    lastUserUpdateSequence: Number(response.lastUserUpdateSequence),
    mainWorktrees: response.mainWorktrees.filter((w) => chosen.has(w.projectId)),
  };
}

/**
 * The sidebar's section of one project group: ListChats' `project_group_id`,
 * the chats started on the group whichever member is their primary, as long
 * as the all-projects list. A server older than the field ignores it and
 * lists every project's chats; the narrowing below keeps only the group's.
 */
export async function listChatsOfGroup(
  groupId: string,
  options: { signal?: AbortSignal; orgId?: string | null } = {},
): Promise<{
  chats: Chat[];
  lastUserUpdateSequence: number;
  mainWorktrees: WorktreeSummary[];
}> {
  const response = await client.listChats(
    {
      projectGroupId: groupId,
      kind: ChatKindFilter.TEXT,
      ...(options.orgId ? { orgId: options.orgId } : {}),
      limit: ALL_PROJECTS_CHAT_LIMIT,
    },
    { signal: options.signal },
  );
  const chats = response.chats.map(convertProtoChat).filter((chat) => chat.projectGroupId === groupId);
  const projects = new Set(chats.map((chat) => chat.projectId));
  return {
    chats,
    lastUserUpdateSequence: Number(response.lastUserUpdateSequence),
    mainWorktrees: response.mainWorktrees.filter((w) => projects.has(w.projectId)),
  };
}

const PHONE_CHATS_PAGE = 100;
/** Pages read at most: a server that kept handing out tokens would otherwise be asked forever. */
const PHONE_CHATS_MAX_PAGES = 50;

/**
 * Every phone chat of the org, most recently active first. A chat that becomes
 * active meanwhile comes again on a later page, and that copy counts; a page
 * may be short or empty while more follow.
 *
 * `known` is false for a server from before phone chats, which ignores the
 * filter and answers with chats of any kind: it cannot say which are calls.
 * `complete` is false when there were more pages than are read.
 */
export async function listPhoneChats(options: { signal?: AbortSignal; orgId?: string | null } = {}): Promise<{ chats: Chat[]; known: boolean; complete: boolean; lastUserUpdateSequence: number }> {
  const byId = new Map<string, Chat>();
  let known = true;
  let sequence = 0;
  let pageToken = "";
  for (let page = 0; page < PHONE_CHATS_MAX_PAGES && known; page++) {
    const response = await client.listChats(
      {
        projectId: "",
        kind: ChatKindFilter.PHONE,
        limit: PHONE_CHATS_PAGE,
        ...(pageToken ? { pageToken } : {}),
        ...(options.orgId ? { orgId: options.orgId } : {}),
      },
      { signal: options.signal },
    );
    if (page === 0) sequence = Number(response.lastUserUpdateSequence);
    for (const chat of response.chats) {
      if (!chat.phoneChat) known = false;
      byId.set(chat.id, convertProtoChat(chat));
    }
    pageToken = response.nextPageToken;
    if (!pageToken) break;
  }
  const chats = known ? [...byId.values()].sort((a, b) => Date.parse(b.lastActive) - Date.parse(a.lastActive)) : [];
  return { chats, known, complete: !pageToken, lastUserUpdateSequence: sequence };
}

/** How many chats the all-projects list asks for: the most recently active. */
export const ALL_PROJECTS_CHAT_LIMIT = 300;

export async function getChat(chatId: string): Promise<Chat> {
  return chatOf(await client.getChat({ chatId }));
}

/**
 * First send: creates a new chat, or starts the existing PENDING chat named by
 * `chat_id`. `builder_test` records a workflow builder's test run (launch kind
 * builder.test; the workflow must be a saved draft the caller owns).
 */
export async function startChat(request: StartChatRequest & { builder_test?: boolean }): Promise<Chat> {
  const response = await client.startChat({
    chatId: request.chat_id,
    projectId: request.project_id,
    generalChat: request.general_chat,
    messages: request.messages.map((m) => ({ role: m.role, content: m.content, displayStyle: m.display_style })),
    title: request.title,
    worktreeId: request.worktree_id,
    daemonId: request.daemon_id || undefined,
    noMachine: request.no_machine || undefined,
    leastBusyMachine: request.least_busy_machine || undefined,
    workflow: request.workflow,
    attachments: request.attachments || [],
    workflowParams: buildWorkflowParamsPayload(request.workflow_params),
    selectedPresets: request.selectedPresets || {},
    builderTest: request.builder_test || undefined,
    clientMessageId: request.client_message_id,
    appName: request.app_name || undefined,
    attachedProjectIds: request.attached_project_ids ?? [],
    projectGroupId: request.project_group_id || undefined,
  });
  return chatOf(response);
}

/**
 * Run a workflow by hand ("Run now"): an attended start recorded as
 * manual.run. Works for automation-only workflows, and can replay a past
 * trigger event.
 */
export async function runNow(options: RunNowOptions): Promise<{ chat: Chat; workflow_id: string; run_id: string }> {
  const response = await client.runNow({
    projectId: options.projectId,
    workflow: options.workflow,
    message: options.message ?? "",
    inputs: buildWorkflowParamsPayload(options.inputs),
    presets: options.presets ?? {},
    worktreeId: options.worktreeId || undefined,
    daemonId: options.daemonId || undefined,
    noMachine: options.noMachine ?? false,
    replay: options.replay ? replayEventToProto(options.replay) : undefined,
    clientMessageId: options.clientMessageId,
  });
  return { chat: chatOf(response), workflow_id: response.workflowId, run_id: response.runId };
}

/**
 * Update chat metadata. Model/temperature/max_tokens are workflow params
 * (updateWorkflowParams); `workflow_name` changes only while the chat's root
 * workflow is pending (the chat has not started).
 */
export async function updateChat(chatId: string, updates: UpdateChatOptions | UpdateChatRequest): Promise<Chat> {
  const response = await client.updateChat({
    chatId,
    title: updates.title,
    worktreeId: updates.worktree_id,
    workflowName: "workflow_name" in updates ? updates.workflow_name : undefined,
  });
  return chatOf(response);
}

export async function deleteChat(chatId: string): Promise<{
  success: boolean;
  message: string;
  permanently_deleted: boolean;
}> {
  const response = await client.deleteChat({ chatId });
  return {
    success: response.success,
    message: response.message,
    permanently_deleted: response.permanentlyDeleted,
  };
}

async function updateChatState(chatId: string, state: ChatState) {
  return client.updateChatState({ chatId, state });
}

export async function archiveChat(chatId: string): Promise<{ message: string }> {
  const response = await updateChatState(chatId, ChatState.ARCHIVED);
  return { message: response.message };
}

/** Restore an archived chat. The server restores its workspace with it. */
export async function unarchiveChat(chatId: string): Promise<{ message: string; worktree_restored: boolean }> {
  const response = await updateChatState(chatId, ChatState.IDLE);
  return { message: response.message, worktree_restored: false };
}

/** Terminate the running workflow. */
export async function cancelChat(chatId: string): Promise<{ status: string; message: string; chat_id: string }> {
  const response = await client.terminateChat({ chatId });
  return { status: response.success ? "cancelled" : "failed", message: response.message, chat_id: chatId };
}

export async function pauseChat(chatId: string): Promise<{ success: boolean; message: string }> {
  const response = await client.pauseChat({ chatId });
  return { success: response.success, message: response.message };
}

/** Resume a paused or expired workflow. */
export async function resumeChat(chatId: string): Promise<{
  success: boolean;
  message: string;
  workflow_id: string;
  run_id: string;
  needs_recovery: boolean;
  recovery_type: number;
}> {
  const response = await client.resumeChat({ chatId });
  return {
    success: response.success,
    message: response.message,
    workflow_id: response.workflowId,
    run_id: response.runId,
    needs_recovery: response.needsRecovery,
    recovery_type: response.recoveryType,
  };
}

/** Dismiss a chat's unread state. */
export async function dismissChat(chatId: string): Promise<{ state: ChatState; changed: boolean; message: string }> {
  const response = await client.dismissChat({ chatId });
  return { state: response.state, changed: response.changed, message: response.message };
}

export async function markChatUnread(chatId: string): Promise<{ state: ChatState; changed: boolean; message: string }> {
  const response = await client.markUnreadChat({ chatId });
  return { state: response.state, changed: response.changed, message: response.message };
}

/** Trigger manual context compaction of a thread. */
export async function compactChat(chatId: string, threadId: string): Promise<{
  success: boolean;
  workflow_id: string;
  run_id: string;
  message: string;
}> {
  const response = await client.compactChat({ chatId, threadId });
  // CompactChatResponse has no success or message: an answer is a success.
  return { success: true, workflow_id: response.workflowId, run_id: response.runId, message: "" };
}

/**
 * Branch a chat from one of its messages. `noMachine` is "Continue without
 * machine": the branch has no machine (no worktree, no daemon).
 */
export async function branchChat(
  chatId: string,
  request: BranchChatRequest & { worktreeId?: string; noMachine?: boolean },
): Promise<{ chat: Chat; startError?: string }> {
  if (!request.messageId) {
    throw new Error("messageId is required for branching");
  }
  const response = await client.branchChat({
    chatId,
    messageId: request.messageId,
    title: request.title,
    worktreeId: request.worktreeId,
    noMachine: request.noMachine || undefined,
  });
  return { chat: chatOf(response), startError: response.startError };
}

/**
 * Pin a chat to a machine. On a chat with no machine this is "Connect a
 * machine": the server clears no_machine in the same write, and the next turn
 * gets the full tool set. An empty daemonId clears the pin.
 */
export async function setChatDaemon(chatId: string, daemonId: string): Promise<Chat> {
  return chatOf(await client.setChatDaemon({ chatId, daemonId }));
}

/**
 * Move an idle chat to another project. Its next turn runs in that project's
 * main checkout, on a machine that has it (the server picks one when
 * `daemonId` is unset). A chat in a branch workspace needs `leaveWorkspace`:
 * the workspace stays with the old project.
 */
export async function moveChatToProject(
  chatId: string,
  projectId: string,
  options: { daemonId?: string; leaveWorkspace?: boolean } = {},
): Promise<Chat> {
  return chatOf(
    await client.moveChatToProject({
      chatId,
      projectId,
      daemonId: options.daemonId,
      leaveWorkspace: options.leaveWorkspace ?? false,
    }),
  );
}

/**
 * Edit a chat's params. The server stores them as the chat's selection (the
 * choice every later run starts from) whether or not a run is live, and
 * signals a live run. `expectedVersion` is the selection version the edit was
 * made against: a stale one is refused with Code.Aborted and the caller
 * refetches. The response carries the selection as stored, after any
 * unservable-model move.
 */
export async function updateWorkflowParams(
  chatId: string,
  params: Record<string, unknown>,
  threadId?: string,
  expectedVersion?: bigint,
): Promise<{ success: boolean; chat_id: string; message: string; selection?: ChatSelection }> {
  const response = await client.updateWorkflowParams({
    chatId,
    params: buildWorkflowParamsPayload(params),
    threadId: threadId || undefined,
    expectedVersion,
  });
  return { success: response.success, chat_id: chatId, message: response.message, selection: response.selection };
}

/** Set what the chat does when its provider is rate-limited. */
export async function updateChatProviderPolicy(
  chatId: string,
  providerPolicy: { onLimit: ProviderPolicy_OnLimit; fallbackModel?: string },
  expectedVersion?: bigint,
): Promise<ChatSelection | undefined> {
  const response = await client.updateChatProviderPolicy({
    chatId,
    providerPolicy: create(ProviderPolicySchema, providerPolicy),
    expectedVersion,
  });
  return response.selection;
}

// ── Messages ────────────────────────────────────────────────────────────────

/** Send a user message and continue the chat's workflow. */
export async function sendMessage(
  chatId: string,
  content: string,
  attachments?: string[],
  options?: {
    workflow?: string | null;
    mode?: string;
    temperature?: number;
    max_tokens?: number;
    workflow_params?: Record<string, unknown>;
    target_thread?: string;
    selected_presets?: Record<string, string>;
    /** The id the client gave this message; a queued row is created with it. */
    client_message_id?: string;
  },
): Promise<{ chatId: string; workflowId: string; runId: string; messageId: string; queued: boolean }> {
  logger.info("[chat-actions.sendMessage] DEBUG options:", { workflow_params: options?.workflow_params });
  await beforeChatSend(chatId);
  const response = await client.sendMessage({
    clientMessageId: options?.client_message_id,
    chatId,
    messages: content ? [{ role: MessageRole.USER, content }] : [],
    attachments: attachments || [],
    workflow: options?.workflow ?? undefined,
    mode: options?.mode,
    temperature: options?.temperature,
    maxTokens: options?.max_tokens ? BigInt(options.max_tokens) : undefined,
    workflowParams: buildWorkflowParamsPayload(options?.workflow_params),
    targetThread: options?.target_thread,
    selectedPresets: options?.selected_presets || {},
  });
  return {
    chatId: response.chatId,
    workflowId: response.workflowId,
    runId: response.runId,
    messageId: response.messageId,
    // The message was queued for the thread's next turn, not saved to
    // history: messageId is the queued row's id.
    queued: response.queued,
  };
}

/**
 * A chat's messages with their content blocks: the most recent `recent`,
 * those before `beforeSeq`, or exactly one thread (`threadId`, its inherited
 * history resolved).
 */
export async function listMessages(
  chatId: string,
  options?: { recent?: number; beforeSeq?: number; threadId?: string },
): Promise<{
  messages: Message[];
  hasMore: boolean;
  oldestSeq: number;
  /** A scroll-back page's errors (see ListMessagesResponse.errors). */
  errors: ChatErrorUpdate[];
}> {
  const response = await client.listMessages({
    chatId,
    recent: options?.recent,
    beforeSeq: options?.beforeSeq ? BigInt(options.beforeSeq) : undefined,
    threadId: options?.threadId,
    // Finished calls' bodies are fetched when shown (hooks/content-block-bodies.ts).
    toolBodies: TRANSCRIPT_TOOL_BODY_MODE,
  });
  return {
    messages: response.messages.map(convertProtoMessage),
    hasMore: response.hasMore,
    oldestSeq: Number(response.oldestSeq),
    errors: response.errors,
  };
}

// ── A thread's mailbox ──────────────────────────────────────────────────────

/**
 * Queue a message directly into a running thread's mailbox, without pausing or
 * touching workflow/pause state: the human-facing counterpart to the
 * spawn_send tool, so a user can steer a running sub-agent without pausing the
 * whole chat.
 */
export async function sendAgentMessage(
  chatId: string,
  threadId: string,
  message: string,
  attachments?: string[],
  clientMessageId?: string,
): Promise<{ success: boolean; message: string }> {
  await beforeChatSend(chatId);
  const response = await client.sendAgentMessage({
    chatId,
    threadId,
    message,
    attachments: attachments ?? [],
    clientMessageId,
  });
  return { success: response.success, message: response.message };
}

/**
 * Revoke a queued entry before the agent drains it. This races the agent's own
 * drain, so `success: false` is a legitimate outcome for a well-formed request:
 * the message was already delivered and the row still stands. Callers must
 * branch on it rather than assuming the cancel took.
 */
export async function cancelQueuedAgentMessage(
  chatId: string,
  messageId: string,
): Promise<{ success: boolean; message: string }> {
  const response = await client.cancelQueuedAgentMessage({ chatId, messageId });
  return { success: response.success, message: response.message };
}

/**
 * Stop what a thread is doing right now so it reads its mailbox at once,
 * instead of at the end of the work already in flight.
 *
 * Takes no message id, deliberately. Interrupt is an action on the THREAD: it
 * cancels the executing tool calls, and the next call_llm delivers whatever
 * the mailbox holds, oldest first. That is what makes "queue a message, then
 * decide to send it now" work without a race — there is no row to update, so
 * there is no window in which the update and the delivery can disagree. Queue
 * first (sendAgentMessage), then interrupt.
 */
export async function interruptThread(
  chatId: string,
  threadId: string,
): Promise<{ cancelledToolCalls: number; undeliverableToolCalls: string[] }> {
  const response = await client.interruptThread({ chatId, threadId });
  return {
    cancelledToolCalls: response.cancelledToolCalls,
    undeliverableToolCalls: response.undeliverableToolCalls,
  };
}

// ── Tool calls ──────────────────────────────────────────────────────────────

export async function cancelToolCall(toolCallId: string): Promise<{
  status: string;
  message: string;
  tool_call_id: string;
  session_id: string;
  chat_id: string;
}> {
  const response = await toolCalls.cancelToolCall({ toolCallId });
  return {
    status: response.success ? "success" : "error",
    message: response.message,
    tool_call_id: response.toolCallId,
    session_id: response.sessionId,
    chat_id: response.chatId,
  };
}

/** Move a running tool call to background execution. */
export async function convertToolCallToBackground(toolCallId: string): Promise<{
  status: string;
  message: string;
  process_id: string;
  tool_call_id: string;
  session_id: string;
  chat_id: string;
}> {
  const response = await toolCalls.convertToBackground({ toolCallId });
  return {
    status: response.success ? "success" : "error",
    message: response.message,
    process_id: response.processId,
    tool_call_id: response.toolCallId,
    session_id: response.sessionId,
    chat_id: response.chatId,
  };
}
