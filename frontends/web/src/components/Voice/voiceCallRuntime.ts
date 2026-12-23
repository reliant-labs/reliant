// Copyright (c) 2026 Reliant Labs

/**
 * The app's voice-call dependencies: the control-plane voice session over a
 * real WebSocket, the browser's mic and speaker, the app's own Connect
 * clients, and a stream of the voice chat's updates.
 *
 * The voice chat is usually not the chat on screen, and the app's chat
 * stream follows only that one (globalUpdatesStore), so a call opens its own
 * StreamChatUpdates for its voice chat for as long as it lasts. Its events
 * wake the voice chat's poll, and its approval events keep the voice chat's
 * cached approvals live, so the call's approval card updates as on screen.
 */

import { ChatStream } from "@reliantlabs/sdk/client";
import { ChatService } from "../../gen/reliant/v1/chat_pb";
import { ApprovalService } from "../../gen/reliant/v1/approval_pb";
import { QuestionService } from "../../gen/reliant/v1/question_pb";
import { FileSystemService } from "../../gen/reliant/v1/filesystem_pb";
import { InboxService } from "../../gen/reliant/v1/inbox_pb";
import { LightToolService } from "../../gen/reliant/v1/light_tool_pb";
import { MemoryService } from "../../gen/reliant/v1/memory_pb";
import { ProjectService } from "../../gen/reliant/v1/project_pb";
import { PullRequestRecordService } from "../../gen/reliant/v1/pull_request_record_pb";
import { SharingService } from "../../gen/reliant/v1/sharing_pb";
import { StreamingService } from "../../gen/reliant/v1/streaming_pb";
import { getAuthTokenProvider } from "../../api/authProvider";
import { trackEvent } from "../../lib/analytics";
import { applyApprovalUpdate } from "../../hooks/approval-queries";
import { connectClient, controlPlaneBaseUrl } from "../../lib/connect";
import { logger } from "../../lib/logger";
import { sendWithDaemonWait } from "../../lib/daemon-retry";
import { pageActivity, streamPageEnvironment } from "../../lib/pageActivity";
import { TRANSCRIPT_TOOL_BODIES } from "../../lib/toolBodies";
import type { ChatUpdate, ToolApprovalUpdate } from "../../types/streaming";
import { archiveChat, unarchiveChat } from "../../hooks/chat-actions";
import { chatKeys } from "../../hooks/chat-queries";
import { chatServiceKeys } from "../../hooks/chat-service-hooks_gen";
import { flushPendingDrafts } from "../../lib/draftFlush";
import { queryClient } from "../../lib/query-client";
import { toast } from "../../lib/toast-manager";
import { requestOrgId } from "../../api/orgInterceptor";
import { useAttachmentStore } from "../../store/attachmentStore";
import { useAuthStore } from "../../store/authStore";
import { useWorkspaceStateStore } from "../../store/workspaceStateStore";
import { createBrowserAudio } from "./audio";
import { isPageOfChat } from "./callPage";
import { putAwayIfEmpty } from "./emptyChat";
import { answerForThisTab, openInAnotherTab } from "./openTabs";
import { readChatAudience } from "./chatAudience";
import { chatTranscriptSink } from "./transcriptWriter";
import { finishTidying, hasUnfinishedTidy, remembered } from "./unfinishedTidy";
import { callActive, registerVoiceCallRuntime, useVoiceCallStore, whilePuttingAway, type VoiceCallDeps } from "./voiceCallStore";
import { bearerProtocols, voiceSessionUrl } from "./voiceProtocol";
import type { SocketLike } from "./voiceSession";

function watchChat(chatId: string, onActivity: () => void): () => void {
  const absorb = (id: string, updates: ChatUpdate[]) => {
    if (id !== chatId) return;
    for (const u of updates) if (u.update_type === "approval") applyApprovalUpdate(chatId, u as ToolApprovalUpdate);
    onActivity();
  };
  const stream = new ChatStream({
    callbacks: { onChatUpdate: absorb, onChatSnapshot: absorb },
    client: () => connectClient(StreamingService),
    toolBodies: TRANSCRIPT_TOOL_BODIES,
    skipTotal: true,
    logger,
    ...streamPageEnvironment(),
  });
  stream.subscribeToChat(chatId);
  return () => stream.stop();
}

/**
 * A connection can be dead without closing after a network change or a frozen
 * page. Only those: coming back to a hidden tab is no reason, the call went on.
 */
function onConnectionDoubt(cb: () => void): () => void {
  return pageActivity().onResume(({ reason }) => {
    if (reason !== "visible" && reason !== "connection-lost") cb();
  });
}

/** Holds a screen wake lock (the browser drops it with the page hidden, so it is taken again when shown). */
function keepAwake(): () => void {
  let lock: WakeLockSentinel | null = null;
  let done = false;
  const take = () => {
    if (done || document.visibilityState !== "visible") return;
    navigator.wakeLock?.request("screen").then(
      (l) => {
        if (done) void l.release();
        else lock = l;
      },
      () => undefined, // refused (low battery): the call goes on without it
    );
  };
  take();
  document.addEventListener("visibilitychange", take);
  return () => {
    done = true;
    document.removeEventListener("visibilitychange", take);
    void lock?.release();
  };
}

interface RouterLike {
  latestLocation?: { href: string };
  state: { location: { href: string } };
  navigate(options: { href: string; replace?: boolean }): unknown;
}
const router = () => (globalThis as { __RELIANT_ROUTER?: RouterLike }).__RELIANT_ROUTER ?? null;
const page = () => router()?.latestLocation?.href ?? router()?.state.location.href ?? "/";

/** Unsent words or files in the chat's composer on this device. */
function hasDraft(chatId: string): boolean {
  flushPendingDrafts();
  const typed = Object.values(useWorkspaceStateStore.getState().projects).some((p) => Object.values(p.worktrees).some((w) => !!w.chatDrafts?.[chatId]?.trim()));
  return typed || useAttachmentStore.getState().getAttachments(chatId).length > 0;
}

/** Leaves the chat's page for `to`. Returns the way back, for a person who has not gone elsewhere since. */
function leaveChat(chatId: string, to: string | null): () => void {
  const was = page();
  if (!isPageOfChat(was.split(/[?#]/)[0], chatId)) return () => undefined;
  const away = to && !isPageOfChat(to.split(/[?#]/)[0], chatId) ? to : "/";
  void router()?.navigate({ href: away, replace: true });
  return () => {
    if (page() === away) void router()?.navigate({ href: was, replace: true });
  };
}

async function setArchived(chatId: string, archived: boolean): Promise<void> {
  await (archived ? archiveChat : unarchiveChat)(chatId);
  void queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
  void queryClient.invalidateQueries({ queryKey: chatServiceKeys.archivedChat });
}

/** `inUse`: beside a draft and another tab, what else keeps the chat. */
function putAwayChat(id: string, title: string, from: string | null, inUse: () => boolean): Promise<boolean> {
  const chat = connectClient(ChatService);
  const sharing = connectClient(SharingService);
  return putAwayIfEmpty(
    {
      clients: { chat, questions: connectClient(QuestionService), approvals: connectClient(ApprovalService) },
      audience: (chatId) => readChatAudience({ chat, sharing }, chatId),
      inUse: async (chatId) => (await openInAnotherTab(chatId)) || hasDraft(chatId) || inUse(),
      leave: (chatId) => leaveChat(chatId, from),
      archive: (chatId) => setArchived(chatId, true),
      restore: (chatId) => setArchived(chatId, false),
      leftArchived: (chatId) =>
        toast.notify("Your voice call's chat is in the Archived list. It could not be restored.", {
          action: { label: "Restore", onClick: () => void setArchived(chatId, false).catch((err: unknown) => toast.error(err)) },
        }),
    },
    id,
    title,
  );
}

/** How long after the sign-in is known: drafts are loaded, and a tab still putting the chat away is done. */
const FINISH_TIDYING_AFTER_MS = 10_000;

/** Puts away the empty chats a page that closed right after a call had left. A chat now on screen or on a call is in use. */
function finishTidyingOnceSignedIn(): void {
  if (!hasUnfinishedTidy()) return;
  let waiting = true;
  const go = (user: string | undefined) => {
    if (!user || !waiting) return;
    waiting = false;
    stop();
    setTimeout(() => {
      void finishTidying(user, ({ id, title }) => {
        const inUse = () => {
          const call = useVoiceCallStore.getState();
          return isPageOfChat(page().split(/[?#]/)[0], id) || (call.chatId === id && callActive(call.phase));
        };
        return whilePuttingAway(id, () => putAwayChat(id, title, null, inUse));
      });
    }, FINISH_TIDYING_AFTER_MS);
  };
  const stop = useAuthStore.subscribe((s) => go(s.user?.id));
  go(useAuthStore.getState().user?.id);
}

export function browserVoiceCallDeps(): VoiceCallDeps {
  const chat = connectClient(ChatService);
  const sharing = connectClient(SharingService);
  const questions = connectClient(QuestionService);
  const approvals = connectClient(ApprovalService);
  const audience = (chatId: string) => readChatAudience({ chat, sharing }, chatId);
  return {
    page,
    putAwayIfEmpty: ({ id, title, from, inCall }) => {
      const tidy = () => putAwayChat(id, title, from, inCall);
      const user = useAuthStore.getState().user?.id;
      return user ? remembered({ id, title, user }, tidy) : tidy();
    },
    sessionUrl: () => {
      const base = controlPlaneBaseUrl();
      return base === null ? null : voiceSessionUrl(base);
    },
    protocols: async () => bearerProtocols(await getAuthTokenProvider().getToken()),
    // A real WebSocket is a SocketLike; its handlers are just typed narrower.
    createSocket: (url, protocols) => new WebSocket(url, protocols) as unknown as SocketLike,
    createAudio: () => createBrowserAudio(({ ms, lostMs, worklet }) => trackEvent("voice_call_mic", { ms, lostMs, worklet })),
    clients: {
      chat: {
        // An asleep machine never holds the call up: the call talks while its chat waits for the machine.
        startChat: (req, options) => sendWithDaemonWait({ action: () => chat.startChat(req, options) }),
        sendMessage: chat.sendMessage,
        listMessages: chat.listMessages,
        getToolResult: chat.getToolResult,
        getChat: chat.getChat,
      },
      questions,
      approvals,
    },
    light: connectClient(LightToolService),
    toolClients: {
      chat,
      inbox: connectClient(InboxService),
      memory: connectClient(MemoryService),
      pullRequests: connectClient(PullRequestRecordService),
      projects: connectClient(ProjectService),
      files: connectClient(FileSystemService),
    },
    audience,
    transcriptSink: chatTranscriptSink(chat),
    watchChat,
    onConnectionDoubt,
    keepAwake,
    orgId: requestOrgId,
    thinkTag: "fast",
  };
}

registerVoiceCallRuntime(browserVoiceCallDeps);
answerForThisTab(() => page().split(/[?#]/)[0]);
finishTidyingOnceSignedIn();
