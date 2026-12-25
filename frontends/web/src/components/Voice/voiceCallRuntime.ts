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
import { convertProtoChat } from "../../hooks/chat-model";
import { applyApprovalUpdate } from "../../hooks/approval-queries";
import { seedChatDetail } from "../../hooks/chat-queries";
import { currentSessionOwner, isCurrentSessionOwner } from "../../lib/auth/sessionOwner";
import { connectClient, controlPlaneBaseUrl } from "../../lib/connect";
import { isElectron } from "../../lib/constants";
import { isAppNavigation } from "../../lib/appNavigation";
import { logger } from "../../lib/logger";
import { getOrgScope } from "../../lib/orgScope";
import { sendWithDaemonWait } from "../../lib/daemon-retry";
import { pageActivity, streamPageEnvironment } from "../../lib/pageActivity";
import { TRANSCRIPT_TOOL_BODIES } from "../../lib/toolBodies";
import type { ChatUpdate, ToolApprovalUpdate } from "../../types/streaming";
import { requestOrgId } from "../../api/orgInterceptor";
import { createBrowserAudio } from "./audio";
import { readChatAudience } from "./chatAudience";
import { chatTranscriptSink } from "./transcriptWriter";
import { registerVoiceCallRuntime, type VoiceCallDeps } from "./voiceCallStore";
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

/** What is used of the Navigation API, which TypeScript's DOM types do not have yet. */
interface NavigateEventLike extends Event {
  navigationType: string;
  downloadRequest: string | null;
  destination: { sameDocument: boolean };
  signal: AbortSignal;
}

/**
 * The browser's own "Leave this page?", for a reload or a closed tab. Not when
 * the app explicitly loads a page (a new build, signing in). Ownership is
 * recorded at that call site, not inferred from `navigate`. A browser without that event is
 * not asked to tell them apart. Nor in the desktop app, where a window that is
 * asked may stay open without a word, or hold up an update.
 */
function askBeforeLeaving(): () => void {
  const { navigation } = window as { navigation?: EventTarget };
  if (!navigation || isElectron()) return () => undefined;
  let ours = false;
  let stopWatching = () => {};
  const clear = () => {
    ours = false;
    stopWatching();
    stopWatching = () => {};
  };
  const onNavigate = (e: Event) => {
    clear();
    const { destination, downloadRequest, navigationType, signal } = e as NavigateEventLike;
    // Going back is the person's, also when it leaves the app.
    ours = isAppNavigation() && !destination.sameDocument && downloadRequest === null && navigationType !== "traverse" && !signal.aborted;
    if (ours) {
      // A stopped request or a response that becomes a download need not unload.
      signal.addEventListener("abort", clear, { once: true });
      stopWatching = () => signal.removeEventListener("abort", clear);
    }
  };
  const onLeave = (e: BeforeUnloadEvent) => {
    if (!ours) {
      e.preventDefault();
      e.returnValue = true; // Chrome before 119
    }
    clear();
  };
  navigation.addEventListener("navigate", onNavigate);
  navigation.addEventListener("navigatesuccess", clear);
  navigation.addEventListener("navigateerror", clear);
  window.addEventListener("beforeunload", onLeave);
  return () => {
    clear();
    navigation.removeEventListener("navigate", onNavigate);
    navigation.removeEventListener("navigatesuccess", clear);
    navigation.removeEventListener("navigateerror", clear);
    window.removeEventListener("beforeunload", onLeave);
  };
}

export function browserVoiceCallDeps(): VoiceCallDeps {
  const chat = connectClient(ChatService);
  const sharing = connectClient(SharingService);
  return {
    sessionUrl: () => {
      const base = controlPlaneBaseUrl();
      return base === null ? null : voiceSessionUrl(base);
    },
    protocols: async () => bearerProtocols(await getAuthTokenProvider().getToken()),
    // A real WebSocket is a SocketLike; its handlers are just typed narrower.
    createSocket: (url, protocols) => new WebSocket(url, protocols) as unknown as SocketLike,
    createAudio: () => createBrowserAudio((report) => trackEvent("voice_call_mic", report)),
    clients: {
      chat: {
        // An asleep machine never holds the call up: the call talks while its chat waits for the machine.
        startChat: async (req, options) => {
          const owner = currentSessionOwner();
          const res = await sendWithDaemonWait({ action: () => chat.startChat(req, options) });
          // The chat's page opens next, and shows the call at once if it need not ask for the chat first.
          if (res.chat && isCurrentSessionOwner(owner)) seedChatDetail(convertProtoChat(res.chat));
          return res;
        },
        sendMessage: chat.sendMessage,
        listMessages: chat.listMessages,
        getToolResult: chat.getToolResult,
        getChat: chat.getChat,
      },
      questions: connectClient(QuestionService), approvals: connectClient(ApprovalService),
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
    audience: (chatId) => readChatAudience({ chat, sharing }, chatId),
    transcriptSink: chatTranscriptSink(chat),
    watchChat,
    onConnectionDoubt,
    keepAwake,
    askBeforeLeaving,
    orgId: requestOrgId,
    thinkTag: "fast",
    generalOrg: () => {
      const scope = getOrgScope();
      if (!scope.ready || !scope.orgId) throw scope.error ?? new Error("Your organization is not available yet. Try again.");
      return scope.orgId;
    },
  };
}

registerVoiceCallRuntime(browserVoiceCallDeps);
