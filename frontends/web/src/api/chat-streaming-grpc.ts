// Copyright (c) 2025 Reliant Labs
// One chat's detail stream (StreamChatUpdates): its snapshot or replay, the
// caught_up marker, then live messages, approvals, tool calls and streaming
// deltas. One connection at a time, for the chat on screen.
//
// It is separate from the user-wide stream (streaming-grpc.ts) on purpose: a
// chat switch cancels and reopens only this stream, so it never pays for a new
// user stream, its global replay, or the user-level events that would stall
// behind it.
//
// The stream and the decoding of its frames are @reliantlabs/sdk's ChatStream;
// this is the app's environment around it (its logger, the page-resume signal,
// the tab-switch profiler and the phases of the chat-open interaction).

import { MOBILE_SNAPSHOT_MESSAGES } from "@reliantlabs/app-core/chat-snapshot";
import { ChatStream, type StreamingClient } from "@reliantlabs/sdk/client";
import { connectClient } from "../lib/connect";
import { withRequestSent } from "./transport";
import { logger } from "../lib/logger";
import { streamPageEnvironment } from "../lib/pageActivity";
import { tabSwitchProfiler } from "../lib/tabSwitchProfiler";
import { TRANSCRIPT_TOOL_BODIES } from "../lib/toolBodies";
import { markChatOpen, noteChatOpenSync, recordingChatOpen } from "../lib/chatOpenInteraction";
import { StreamingService } from "../gen/reliant/v1/streaming_pb";
import type { ChatStreamCallbacks } from "../types/streaming";
import { surfaceForPath } from "../lib/surface";
import { chatStreamDeliveryProbe } from "./chatStreamDeliveryProbe";

/**
 * The streaming client, with each StreamChatUpdates request marking its
 * chat's open `stream_requested` when it is handed to fetch (see
 * api/transport.ts requestSentKey). Between `subscribe` (selectChat asked for
 * the stream) and this mark is the time the request spent in the page: the
 * interceptors, the token lookup, and anything that held the main thread.
 */
function markingStreamRequests(client: StreamingClient): StreamingClient {
  return {
    ...client,
    streamChatUpdates: (request, options) => {
      const chatId = request.chatId ?? "";
      const sinceSequence = Number(request.sinceSeq ?? 0n);
      const probe = chatStreamDeliveryProbe(recordingChatOpen(chatId), options?.signal);
      const stream = client.streamChatUpdates(request, {
        ...options,
        contextValues: withRequestSent(options?.contextValues, () => {
          markChatOpen(chatId, "stream_requested", { since_sequence: sinceSequence });
          if (tabSwitchProfiler.isEnabled()) {
            tabSwitchProfiler.mark("grpc-stream-request-sent", { chatId });
          }
        }),
        ...(probe && {
          onHeader: (headers: Headers) => {
            probe.onHeader(headers);
            options?.onHeader?.(headers);
          },
        }),
      });
      return probe ? probe.observe(stream) : stream;
    },
  };
}

/**
 * Messages a phone's snapshot carries, against the server's 200. A snapshot
 * is the one large response of an open, and over a slow link it is the whole
 * wait: prod 6aa34235 (2026-12-25), 659KB built in 0.5s, read in 6.8s.
 * Scroll-back pages in the rest.
 */
export { MOBILE_SNAPSHOT_MESSAGES } from "@reliantlabs/app-core/chat-snapshot";

function snapshotMessages(): number | undefined {
  if (typeof window === "undefined") return undefined;
  return surfaceForPath(window.location.pathname) === "mobile" ? MOBILE_SNAPSHOT_MESSAGES : undefined;
}

export class ChatStreamingService extends ChatStream {
  constructor(callbacks: ChatStreamCallbacks, projectId?: string) {
    super({
      callbacks,
      projectId,
      // The snapshot and replay send finished calls' bodies elided; live
      // frames stay full (lib/toolBodies.ts).
      toolBodies: TRANSCRIPT_TOOL_BODIES,
      // Nothing in the app reads the snapshot's message total (paging uses
      // hasMore/oldestSeq), and counting a long chat was the slowest read
      // of its open.
      skipTotal: true,
      snapshotMessages,
      client: () => markingStreamRequests(connectClient(StreamingService)),
      logger,
      ...streamPageEnvironment(),
      hooks: {
        onSubscribe: (chatId) => {
          markChatOpen(chatId, "subscribe");
          if (tabSwitchProfiler.isEnabled()) {
            tabSwitchProfiler.mark("grpc-stream-subscribe-chat", { chatId });
          }
        },
        onSnapshotReceived: ({ chatId, messages, otherUpdates }) => {
          noteChatOpenSync(chatId, "snapshot");
          markChatOpen(chatId, "snapshot_received", { messages, other_updates: otherUpdates });
          if (tabSwitchProfiler.isEnabled()) {
            tabSwitchProfiler.mark("grpc-stream-sync-snapshot-received", {
              chatId,
              messageCount: messages,
              otherUpdates,
            });
          }
        },
        onReplayStarted: ({ chatId, sinceSequence, updates }) => {
          noteChatOpenSync(chatId, "replay");
          markChatOpen(chatId, "replay_started", { since_sequence: sinceSequence, updates });
        },
        onCaughtUp: ({ chatId, sync, initialSync, replayedUpdates, latestSequence }) => {
          noteChatOpenSync(chatId, sync);
          markChatOpen(chatId, "caught_up", {
            sync,
            initial_sync: initialSync,
            replayed_updates: replayedUpdates,
            latest_sequence: latestSequence,
          });
        },
      },
    });
  }
}
