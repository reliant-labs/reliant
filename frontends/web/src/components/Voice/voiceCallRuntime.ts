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
import { StreamingService } from "../../gen/reliant/v1/streaming_pb";
import { getAuthTokenProvider } from "../../api/authProvider";
import { applyApprovalUpdate } from "../../hooks/approval-queries";
import { connectClient, controlPlaneBaseUrl } from "../../lib/connect";
import { logger } from "../../lib/logger";
import { streamPageEnvironment } from "../../lib/pageActivity";
import { TRANSCRIPT_TOOL_BODIES } from "../../lib/toolBodies";
import type { ChatUpdate, ToolApprovalUpdate } from "../../types/streaming";
import { createBrowserAudio } from "./audio";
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

export function browserVoiceCallDeps(): VoiceCallDeps {
  const chat = connectClient(ChatService);
  return {
    sessionUrl: () => {
      const base = controlPlaneBaseUrl();
      return base === null ? null : voiceSessionUrl(base);
    },
    protocols: async () => bearerProtocols(await getAuthTokenProvider().getToken()),
    // A real WebSocket is a SocketLike; its handlers are just typed narrower.
    createSocket: (url, protocols) => new WebSocket(url, protocols) as unknown as SocketLike,
    createAudio: createBrowserAudio,
    clients: { chat, questions: connectClient(QuestionService), approvals: connectClient(ApprovalService) },
    transcriptSink: chatTranscriptSink(chat),
    watchChat,
    thinkTag: "fast",
  };
}

registerVoiceCallRuntime(browserVoiceCallDeps);
