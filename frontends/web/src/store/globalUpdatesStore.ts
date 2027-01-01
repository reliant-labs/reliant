/**
 * Global Updates Store
 *
 * Owns the two live streams: the user-wide stream (chat list, activity,
 * projects, worktrees, background processes, daemon signals) and the stream
 * of the one chat on screen (its messages, approvals, tool calls and deltas).
 * They connect independently: opening another chat replaces only the chat
 * stream.
 */

import { create, type StoreApi } from "zustand";
import { notifyManager } from "@tanstack/react-query";
import { UserStreamingService } from "../api/streaming-grpc";
import { ChatStreamingService } from "../api/chat-streaming-grpc";
import type { UserUpdate, ChatUpdate, ConnectionStatus, ContextUsageInfo, MessagePaginationInfo } from "../types/streaming";
import { useChatStore, initGlobalUpdatesStoreRef } from "./chatStore";
import { ChatState, type ChatSelection } from "../gen/reliant/v1/chat_pb";
import type { Chat } from "../types/chat";
import { useActivityStore, ChatActivity } from "./activityStore";
import { BackgroundProcessStatus } from "../gen/reliant/v1/common_pb";
import { UserUpdateType } from "../gen/reliant/v1/streaming_pb";

import { useProjectStore } from "./projectStore";
import { leaveSharedChat, openChat } from "./openChat";
import { beginWorkspaceOpen, followOpenChatWorkspace } from "../lib/openChatInWorkspace";
import { useChatNavigationStore } from "./chatNavigationStore";
import { patchBackgroundProcessPorts, upsertBackgroundProcess, type BackgroundProcess } from "../hooks/background-queries";
import { upsertPackageProcess } from "../hooks/package-queries";
import { logger } from "../lib/logger";
import { failChatOpen } from "../lib/chatOpenInteraction";
import { heartbeatOomKills, type ProcessOomKills } from "../lib/machineMemory";
import { getEventBus } from "../lib/events";
import { queryClient } from "../lib/query-client";
import { reconcileDaemonHeartbeat } from "../hooks/useDaemonStatus";
import { invalidateDaemonList } from "../hooks/daemon-registry-queries";
import { useGlobalDataStore } from "./globalDataStore";
import { chatKeys, patchChatCaches, removeChatFromListCache, getChatFromCache, resolveChat, setChatSelection, markChatSelectionsUnmaintained } from "../hooks/chat-queries";
import { chatServiceKeys } from "../hooks/chat-service-hooks_gen";
import { isNewerSelection, selectionFromPayload, type SelectionPayload } from "../lib/chatSelection";
import { setMessagesMetaInCache } from "../hooks/message-queries";
import { triggersInvalidatingUpdate } from "../hooks/trigger-queries";
import { childRunsListing, runsInvalidatingUpdate, runsMovedBy } from "../hooks/run-queries";
import { inboxInvalidatingUpdate } from "../hooks/inbox-queries";
import { STREAM_INVALIDATED_SCOPES } from "./streamInvalidatedScopes";
import { showWorkflowCompletionNotification, showWorkflowFailedNotification, showApprovalRequiredNotification, getNotificationPermission } from "../lib/notifications";
import { getNotificationSoundOptions, useNotificationStore } from "./notificationStore";
import { triggerRefetch, type RefetchType } from "./refetchStore";
import { createCoalescedInvalidator, documentVisibility } from "../lib/coalescedInvalidation";
import { setDaemonLastSeen } from "../api/transport";
import { toast } from "../lib/toast-manager";
import { publishDraftUpdate } from "./workflowDraftUpdates";
import { getActiveOrgId } from "./activeOrgStore";
import { isOtherOrgUpdate, type OrgLookup } from "./orgUpdateFilter";
import { getCachedProjects } from "../hooks/project-queries";

const LOG_PREFIX = "[🌐 GlobalUpdates]";

/**
 * Republish the drain announcements in a chat-update batch onto the event bus.
 *
 * The mailbox strip is fed by a poll, so before this signal existed the only
 * thing that retired a drained row was the next poll happening to come back
 * without it — leaving the message rendered in the transcript AND in the strip
 * for up to a poll interval. The announcement rides the same ordered channel
 * as the messages it describes, so publishing it right after those messages
 * are committed closes that window rather than shrinking it.
 */
function publishDrainedMailboxRows(chatId: string, updates: ChatUpdate[]): void {
  for (const update of updates) {
    if (update.update_type !== "agent_messages_drained") continue;
    if (!update.message_ids?.length) continue;

    getEventBus().emit("agentMailbox:drained", {
      chatId,
      thread: update.thread,
      messageIds: update.message_ids,
    });
  }
}

/**
 * How long a daemon may go without a heartbeat before the daemon list is
 * re-read on that account.
 *
 * Every attach, detach and lifecycle change is announced on the user stream,
 * except one: a gateway that dies outright never runs its disconnect path, so
 * its daemons just stop heartbeating. The registry keeps reporting such a
 * daemon as attached until its lease is 90s stale (daemonAttachmentStaleThreshold
 * on the server), then quietly reports it offline — with no event. Waiting out
 * that window plus a margin, then reading once, catches the flip when it
 * happens, which is what the old 5s poll found and the 60s fallback poll alone
 * would find up to a minute late.
 */
const DAEMON_HEARTBEAT_SILENCE_MS = 95_000;
const heartbeatSilenceTimers = new Map<string, ReturnType<typeof setTimeout>>();

/** (Re)arm the silence watchdog for one daemon. Exported for tests. */
export function noteDaemonHeartbeat(daemonId: string): void {
  const existing = heartbeatSilenceTimers.get(daemonId);
  if (existing) clearTimeout(existing);
  heartbeatSilenceTimers.set(
    daemonId,
    setTimeout(() => {
      heartbeatSilenceTimers.delete(daemonId);
      invalidateDaemonList(queryClient);
    }, DAEMON_HEARTBEAT_SILENCE_MS),
  );
}

/** Drop every pending silence watchdog. Exported for tests. */
export function resetDaemonHeartbeatWatchdogs(): void {
  for (const timer of heartbeatSilenceTimers.values()) clearTimeout(timer);
  heartbeatSilenceTimers.clear();
}

/**
 * The least time between two stream-driven refetches of one list (the Inbox,
 * the Runs list). The Inbox and the Runs list span every chat, so every chat's
 * activity change marks them stale; refetching on each one sent hundreds of
 * ListInbox/ListRuns calls a minute from one client (2026-10-23). The first
 * change still refetches at once; the rest wait for this and for the previous
 * refetch to settle, and the last one is always fetched.
 */
export const STREAM_REFETCH_INTERVAL_MS = 2_000;

/**
 * A slow list waits longer: the next stream-driven refetch starts no sooner
 * than this multiple of the last one's duration after it started, so a list
 * the server takes 3 s to answer is refetched every 6 s, not back to back.
 * ListInbox's server p50 reached 1.6 s and p95 3.6 s on 2026-11-17, at about
 * one call every 2.4 s from one user's tabs.
 */
export const STREAM_REFETCH_LATENCY_MULTIPLE = 2;

// Hidden tabs and minimised windows refetch nothing: the stream marks their
// lists stale, and they read them once when shown (coalescedInvalidation).
const streamInvalidation = createCoalescedInvalidator(queryClient, STREAM_REFETCH_INTERVAL_MS, {
  visibility: documentVisibility,
  latencyMultiple: STREAM_REFETCH_LATENCY_MULTIPLE,
});

/** Drop pending stream-driven refetches. Exported for tests. */
export function resetStreamInvalidation(): void {
  streamInvalidation.reset();
}

// Timestamp when the app started - only notify for events after this
const appStartTime = Date.now();

// Update IDs that already produced an OS notification. Gap-resyncs replay
// recent updates from the DB (idempotent for state patching), so
// notifications need their own dedup to not fire twice.
const notifiedUpdateIds = new Set<string>();
const NOTIFIED_UPDATE_IDS_MAX = 500;

// Set (to the wall time it happened) when the stream errors or ends; the next
// successful connect then refreshes list state as a safety net (the
// reconnect's DB replay restores update-driven state, but ephemeral signals
// like REFETCH are not replayed). Null while the stream is undisturbed.
let streamDisruptedAt: number | null = null;

// The same, for the chat stream. Its replay restores the transcript; what it
// cannot replay is the open chat's cross-project user updates (live only), so
// its recovery re-reads that one chat.
let chatStreamDisruptedAt: number | null = null;

/**
 * Only data last read BEFORE the stream went down can have missed an
 * ephemeral signal. A query the user already re-read since then — the window
 * focus refetch on returning to the tab usually beats the reconnect by a
 * second — is current, and refetching it again is the duplicate burst that
 * every resume used to pay (ListDaemons and GetChat twice, ListChats three
 * times, all onto a connection that had often just died).
 */
export function readBeforeDisruption(disruptedAt: number) {
  // `<=`: a read in the same millisecond as the disruption cannot be ordered
  // against it, so it is refreshed.
  return (query: { state: { dataUpdatedAt: number } }): boolean =>
    query.state.dataUpdatedAt <= disruptedAt;
}

/**
 * The reconnect sweep: every root the stream invalidates
 * (STREAM_INVALIDATED_SCOPES) is re-read once, because any signal for it sent
 * while the stream was down is gone. Only reads made before the disruption
 * (readBeforeDisruption), and only observed ones; an unmounted read is marked
 * stale. Through the stream's own coalesced invalidator, so the sweep is one
 * pass and the catch-up replay's own invalidations of the same roots join it
 * instead of refetching each root again.
 */
function sweepStreamInvalidatedScopes(disruptedAt: number): void {
  const stale = readBeforeDisruption(disruptedAt);
  for (const root of Object.values(STREAM_INVALIDATED_SCOPES)) {
    streamInvalidation.invalidate(root, stale);
  }
}

/**
 * THE single write path for chat metadata updates arriving over the stream:
 * patches the React Query list/detail caches (the single source of truth for
 * Chat objects). Never fabricates entries — unknown chats are left to a list
 * refetch.
 */
function applyChatPatch(
  projectId: string | undefined,
  chatId: string,
  patch: Partial<Chat>
): void {
  patchChatCaches(projectId, chatId, patch);
}

interface GlobalUpdatesState {
  // User-wide feed connection and resume cursor.
  connectionStatus: ConnectionStatus;
  lastSequence: number;
  
  // Last known daemon heartbeat (unix seconds). Set via DAEMON_HEARTBEAT events.
  daemonLastSeen: number | null;

  // Detected listener ports per daemon (from heartbeat detected_ports —
  // loopback/wildcard LISTEN sockets inside a cloud workspace). Drives the
  // "Open preview" affordance next to the daemon status dot.
  daemonDetectedPorts: Record<string, number[]>;

  // Process OOM kills per daemon (from heartbeat oom_kills /
  // last_oom_kill_at_ms): processes the kernel killed at the machine's memory
  // limit, which restart nothing and so reach the app no other way. Drives
  // OomKillBanner's process-kill notice.
  daemonProcessOomKills: Record<string, ProcessOomKills>;

  // The detail connection status belongs only to this subscription.
  subscribedChatId: string | null;
  chatConnectionStatus: ConnectionStatus;

  // Set while a screen is still reading the sequence to resume from (a run's
  // page, retrying the chat list): until then connect() would start at zero.
  awaitingResumePoint: boolean;

  // The user-wide stream.
  wsService: UserStreamingService | null;
  // The stream of the subscribed chat. Created on the first subscription and
  // replaced after disconnect(), so a chat the server once refused is tried
  // again by a fresh connection, as before.
  chatStream: ChatStreamingService | null;
  
  // Actions
  setLastSequence: (seq: number) => void;
  connect: () => void;
  disconnect: () => void;
  // retryRefused: ask again for a chat the server refused before (only for
  // an explicit open by the person; the self-healing reconcile never does).
  subscribeToChatDetails: (chatId: string, options?: { retryRefused?: boolean }) => void;
  // Pass the chat the caller subscribed to. The call is ignored unless that
  // chat is still the subscribed one, so a late effect cleanup cannot tear
  // down a subscription that now belongs to a different chat.
  unsubscribeFromChatDetails: (chatId?: string) => void;
  // Self-healing invariant: the RENDERED chat is the source of truth for
  // what should be subscribed. Callers should invoke this on every render of
  // the active chat (and whenever connection state changes), not just once
  // at selection time — a subscription lost to another component stealing
  // the chat stream otherwise never gets reclaimed. No-op for a null id;
  // idempotent when the rendered chat already matches the subscription
  // (delegates to subscribeToChatDetails's own service-truth guard).
  reconcileChatSubscription: (renderedChatId: string | null) => void;
  
  // Internal handlers
  handleUpdate: (updates: UserUpdate[]) => void;
  // User updates the chat stream forwards (the open chat's cross-project
  // ones): routed like any other, but they never move lastSequence, the user
  // stream's resume cursor.
  handleChatStreamUserUpdates: (updates: UserUpdate[]) => void;
  handleChatUpdate: (chatId: string, updates: ChatUpdate[]) => void;
  handleChatSnapshot: (chatId: string, updates: ChatUpdate[]) => void;
  handleChatPaginationInfo: (chatId: string, pagination: MessagePaginationInfo) => void;
  handleChatContextUsage: (chatId: string, contextUsage: ContextUsageInfo) => void;
  handleStatusChange: (status: ConnectionStatus) => void;
  handleChatStreamStatusChange: (chatId: string, status: ConnectionStatus) => void;
  handleSync: (lastSequence: number) => void;
  handleError: (error: string) => void;
}

export const useGlobalUpdatesStore = create<GlobalUpdatesState>((set, get) => ({
  connectionStatus: "disconnected",
  lastSequence: 0,
  daemonLastSeen: null,
  daemonDetectedPorts: {},
  daemonProcessOomKills: {},
  subscribedChatId: null,
  chatConnectionStatus: "disconnected",
  wsService: null,
  chatStream: null,
  awaitingResumePoint: false,

  setLastSequence: (seq: number) => {
    set({ lastSequence: seq });
  },

  connect: () => {
    const state = get();
    
    // Already connected or connecting
    if (state.wsService?.isConnected() || state.connectionStatus === "connecting") {
      logger.debug(`${LOG_PREFIX} Already connected or connecting`);
      return;
    }

    // Guard: don't connect with sinceSeq=0 if chats haven't loaded yet.
    // The ModernApp effect ensures loadChats() completes (setting lastSequence)
    // before calling connect(). If something else calls connect() early
    // (e.g. subscribeToChatDetails before loadChats), bail out — the
    // ModernApp effect will handle the connection properly.
    if (state.lastSequence === 0 && (state.awaitingResumePoint || !useChatStore.getState().hasLoaded)) {
      logger.info(`${LOG_PREFIX} Deferring connect — chats not loaded yet (lastSequence=0)`);
      return;
    }

    logger.info(`${LOG_PREFIX} Connecting user stream`, {
      lastSequence: state.lastSequence,
    });

    const wsService = new UserStreamingService({
      onUpdate: (updates) => get().handleUpdate(updates),
      onStatusChange: (status) => get().handleStatusChange(status),
      onSync: (lastSequence) => get().handleSync(lastSequence),
      onError: (error) => get().handleError(error),
    });

    set({ wsService });
    // The global window receives all projects without reconnecting on a
    // context switch. Chat detail still streams independently, immediately.
    wsService.start(state.lastSequence);
    state.chatStream?.setProjectScope(undefined);
  },

  disconnect: () => {
    const state = get();
    if (state.chatStream) {
      state.chatStream.stop();
    }
    if (state.wsService) {
      logger.info(`${LOG_PREFIX} Disconnecting user stream`);
      state.wsService.stop();
      // Selections are kept current only by this stream (they never revalidate
      // on mount), and nothing delivers their changes while it is closed.
      markChatSelectionsUnmaintained();
    }
    if (state.wsService || state.chatStream) {
      set({
        wsService: null,
        chatStream: null,
        connectionStatus: "disconnected",
        subscribedChatId: null,
        chatConnectionStatus: "disconnected",
      });
    }
  },

  subscribeToChatDetails: (chatId: string, options?: { retryRefused?: boolean }) => {
    const state = get();
    if (options?.retryRefused) state.chatStream?.forgetRefusal(chatId);
    // Trust the service, not this store's flag. subscribedChatId is set
    // optimistically below, before the connection is known to have
    // succeeded, so on its own it cannot distinguish "subscribed" from
    // "tried to subscribe and failed" — and treating the latter as the
    // former would make every retry a no-op.
    const serviceHasChat =
      state.chatStream?.getChatId() === chatId &&
      state.chatStream?.isConnected();
    if (state.subscribedChatId === chatId && serviceHasChat) {
      logger.debug(`${LOG_PREFIX} Already subscribed to chat`, { chatId: chatId.slice(0, 8) });
      return;
    }

    const chatStream = state.chatStream ?? createChatStream(get, set);
    logger.info(`${LOG_PREFIX} Asserting chat subscription`, {
      chatId: chatId.slice(0, 8),
      serviceChatId: chatStream.getChatId()?.slice(0, 8),
      connected: chatStream.isConnected(),
    });
    // A switch cannot inherit the previous chat's status. The SDK publishes
    // "connecting" when it actually starts an attempt; it may back off first.
    set({
      chatStream,
      subscribedChatId: chatId,
      chatConnectionStatus: state.subscribedChatId === chatId
        ? state.chatConnectionStatus
        : "disconnected",
    });
    // Only the chat stream (re)connects; the user stream is untouched.
    chatStream.subscribeToChat(chatId);
    // The service declines a chat the server has already refused (see
    // ChatStreamingService.dropRefusedChat); mirror what it actually holds.
    const held = chatStream.getChatId() ?? null;
    if (held !== chatId) {
      set({
        subscribedChatId: held,
        chatConnectionStatus: held === state.subscribedChatId ? state.chatConnectionStatus : "disconnected",
      });
    }

    // A screen can subscribe before the shell has connected the user stream.
    // connect() defers until chats have loaded, in which case the shell's
    // useUpdateStreamConnection connects once they have.
    if (!get().wsService) get().connect();
  },

  unsubscribeFromChatDetails: (chatId?: string) => {
    const state = get();
    if (!state.subscribedChatId) return;

    // Ownership check. React effect cleanups run after the next effect body
    // has already resubscribed, and components unmount while the chat they
    // referenced is still on screen. Without this, such a cleanup silently
    // unsubscribes the chat the user is actively viewing: the stream stays
    // connected and heartbeating (so the liveness watchdog never fires) but
    // no chat events arrive, and reselecting the same chat is a no-op
    // because selectChat early-returns on an unchanged activeChatId. The
    // only escape is opening a different chat.
    if (chatId !== undefined && chatId !== state.subscribedChatId) {
      logger.debug(`${LOG_PREFIX} Ignoring stale unsubscribe`, {
        requested: chatId.slice(0, 8),
        subscribed: state.subscribedChatId.slice(0, 8),
      });
      return;
    }

    const oldChatId = state.subscribedChatId;
    logger.info(`${LOG_PREFIX} Unsubscribing from chat detail events`, {
      chatId: oldChatId.slice(0, 8),
    });

    // Thread activity is deliberately NOT cleared here. It is cached chat
    // state like the messages, and the stream resumes this chat from a cursor
    // on reopen: the replay re-delivers only threads that CHANGED since that
    // cursor, so clearing here would drop every one that did not. A chat
    // switch never cleared it either; evictChat and reset still do.

    set({ subscribedChatId: null, chatConnectionStatus: "disconnected" });

    state.chatStream?.unsubscribe();
  },

  reconcileChatSubscription: (renderedChatId: string | null) => {
    if (!renderedChatId) return;

    const state = get();
    const serviceChatId = state.chatStream?.getChatId();
    const isReconciled =
      state.subscribedChatId === renderedChatId &&
      serviceChatId === renderedChatId &&
      state.chatStream?.isConnected();
    if (isReconciled) return;

    // Mismatch between what's rendered and what's subscribed — this is
    // exactly the "stuck chat" bug: some other component took the chat
    // stream over (or a refusal or teardown dropped it) and nothing ever
    // re-asserted it. Logged at INFO because that mismatch is
    // otherwise invisible until a user reports missing messages.
    logger.info(`${LOG_PREFIX} Reconciling chat subscription`, {
      renderedChatId: renderedChatId.slice(0, 8),
      subscribedChatId: state.subscribedChatId?.slice(0, 8) ?? null,
      serviceChatId: serviceChatId?.slice(0, 8) ?? null,
    });
    get().subscribeToChatDetails(renderedChatId);
  },

  handleUpdate: (updates) => {
    for (const update of updates) {
      // Track the highest sequence number
      if (update.sequence_number > get().lastSequence) {
        set({ lastSequence: update.sequence_number });
      }
    }
    routeUserUpdates(updates, set);
  },

  handleChatStreamUserUpdates: (updates) => {
    const { own, memberActivity } = splitMemberActivity(updates);
    memberActivity.forEach(handleChatActivityChanged);
    routeUserUpdates(own, set);
  },

  handleStatusChange: (status) => {
    const prevStatus = get().connectionStatus;
    logger.info(`${LOG_PREFIX} Connection status: ${prevStatus} -> ${status}`);
    set({ connectionStatus: status });

    if ((status === "error" || status === "disconnected") && streamDisruptedAt === null) {
      streamDisruptedAt = Date.now();
    }

    // After a disruption, refresh once reconnected. The stream's own DB
    // replay (since_seq catch-up) restores update-driven state; the sweep
    // covers ephemeral signals (REFETCH events and daemon announcements are
    // deliberately not replayed).
    // NOTE: the old condition (`prevStatus !== "connecting"`) could never
    // fire — every path to "connected" goes through "connecting".
    if (status === "connected" && streamDisruptedAt !== null) {
      const disruptedAt = streamDisruptedAt;
      streamDisruptedAt = null;
      logger.info(`${LOG_PREFIX} Reconnected after disruption - refreshing stream-invalidated caches`);
      useChatStore.getState().loadChats().catch((err) => {
        logger.warn(`${LOG_PREFIX} Failed to refresh chats on reconnect`, { error: err });
      });
      sweepStreamInvalidatedScopes(disruptedAt);
    }
  },

  handleChatStreamStatusChange: (chatId, status) => {
    if (get().subscribedChatId !== chatId) return;
    set({ chatConnectionStatus: status });
    if ((status === "error" || status === "disconnected") && chatStreamDisruptedAt === null) {
      chatStreamDisruptedAt = Date.now();
      // The stream does not carry the reader's level on another person's
      // chat; a demotion or a revoke ENDS it (chat-collaboration.md §11.1).
      // Re-read the chat now, so the composer gives way to the read-only
      // notice (or comes back) without a reload.
      if (getChatFromCache(chatId)?.viewerAccess) {
        try {
          void queryClient.invalidateQueries({ queryKey: chatKeys.detail(chatId) });
        } catch { /* bus not ready */ }
        // A member's activity came from this stream alone: with it gone the
        // run's state is unknown, not what it last said. The reopened stream
        // starts with the state as it is (an activity frame), if the reader
        // may still follow it.
        useActivityStore.getState().removeActivity(chatId);
      }
    }
    if (status === "connected" && chatStreamDisruptedAt !== null) {
      const stale = readBeforeDisruption(chatStreamDisruptedAt);
      chatStreamDisruptedAt = null;
      // The replay restored the transcript. The chat's own record may have
      // changed through updates the chat stream carries live only (another
      // project's), so re-read it if it was last read before the outage.
      try {
        void queryClient.invalidateQueries({ queryKey: chatKeys.detail(chatId), predicate: stale });
      } catch { /* bus not ready */ }
    }
  },

  handleSync: (lastSequence) => {
    // Informational only. The resume cursor must track PROCESSED updates:
    // the server sends sync before replaying catch-up, so adopting its value
    // here could skip updates if the stream drops mid-replay. lastSequence
    // is advanced by handleUpdate (per update) and seeded by loadChats.
    logger.info(`${LOG_PREFIX} Sync received, server lastSequence: ${lastSequence}`);
  },

  handleError: (error) => {
    logger.error(`${LOG_PREFIX} Error: ${error}`);
  },

  handleChatUpdate: (chatId, updates) => {
    // Route incremental chat updates (merge semantics), then announce the
    // mailbox rows this batch drained. AFTER the messages are committed, and
    // in one React Query batch: both cache writes reach their observers in
    // the same flush, so the strip never renders empty against a transcript
    // that has not shown the message yet, nor shows it alongside the
    // transcript. Outside a batch each write schedules its own notification
    // and a render can land between them. The reverse order would open the
    // empty gap outright.
    notifyManager.batch(() => {
      useChatStore.getState().processChatStreamUpdates(chatId, updates);
      publishDrainedMailboxRows(chatId, updates);
    });
  },

  handleChatSnapshot: (chatId, updates) => {
    // Route snapshot updates (replace semantics — prevents cross-chat message
    // leaking). A reconnect replays the drain announcements alongside the
    // messages they describe; publishing them here too means a client that
    // was offline through a drain still retires those rows on the way back,
    // instead of showing them until the next poll. One batch, as above.
    notifyManager.batch(() => {
      useChatStore.getState().processChatStreamUpdates(chatId, updates, true);
      publishDrainedMailboxRows(chatId, updates);
    });
  },

  // Pagination info rides alongside the chat snapshot. The snapshot is BOUNDED
  // to the newest N messages, so these three numbers are the only thing that
  // tells the UI a long chat is truncated and where to resume paging from.
  // They are stored ON the message envelope (not in Zustand) so they stay
  // adjacent to the messages they describe and survive the stream's
  // message-only patches — see message-queries.ts.
  // The stream asks the server not to count the chat (skipTotal), so the
  // snapshot's total is 0 and is not written: the envelope keeps its own.
  handleChatPaginationInfo: (chatId, pagination) => {
    logger.debug(`${LOG_PREFIX} Chat pagination info`, {
      chatId: chatId.slice(0, 8),
      hasMore: pagination.hasMore,
      oldestSeq: pagination.oldestSeq,
    });

    setMessagesMetaInCache(chatId, {
      hasMore: pagination.hasMore,
      oldestSeq: pagination.oldestSeq,
    });
  },

  handleChatContextUsage: (chatId, contextUsage) => {
    const existingChatUsage = useChatStore.getState().contextUsage[chatId] || {};
    useChatStore.setState((state) => ({
      contextUsage: {
        ...state.contextUsage,
        [chatId]: {
          ...existingChatUsage,
          [chatId]: {
            threadTokenCount: contextUsage.threadTokenCount,
            compactionThreshold: contextUsage.compactionThreshold,
          },
        },
      },
    }));
  },
}));

type StoreGet = StoreApi<GlobalUpdatesState>["getState"];
type StoreSet = StoreApi<GlobalUpdatesState>["setState"];

// The chat stream's callbacks. Every chat event carries the chat the stream
// delivered it for, so a late frame can never be filed under another chat.
function createChatStream(get: StoreGet, set: StoreSet): ChatStreamingService {
  const chatStream = new ChatStreamingService(
    {
      onChatUpdate: (chatId, updates) => get().handleChatUpdate(chatId, updates),
      onChatSnapshot: (chatId, updates) => get().handleChatSnapshot(chatId, updates),
      onChatPaginationInfo: (chatId, pagination) => get().handleChatPaginationInfo(chatId, pagination),
      onChatContextUsage: (chatId, contextUsage) => get().handleChatContextUsage(chatId, contextUsage),
      onUserUpdates: (updates) => get().handleChatStreamUserUpdates(updates),
      // The SDK suppresses status from superseded attempts. Attribute the
      // remaining events to the emitting service's chat, never the next selection.
      onStatusChange: (status) => {
        const chatId = chatStream.getChatId();
        if (chatId && get().chatStream === chatStream) get().handleChatStreamStatusChange(chatId, status);
      },
      onError: (error) => {
        logger.warn(`${LOG_PREFIX} Chat stream error: ${error}`);
        if (get().chatStream === chatStream) failChatOpen(chatStream.getChatId(), "stream_error");
      },
      // Delta resume: chatStore owns each chat's cached state, so it owns the
      // cursor describing it and decides whether a reopen may replay.
      onChatCursorRelease: (chatId, sequence) =>
        useChatStore.getState().recordChatStreamCursor(chatId, sequence),
      resolveChatResumeSequence: (chatId) =>
        useChatStore.getState().resumeChatStreamFrom(chatId),
      onChatSyncPending: (chatId) =>
        useChatStore.getState().setChatSyncPending(chatId),
      onChatSubscriptionRejected: (chatId) => {
        failChatOpen(chatId, "rejected");
        if (get().subscribedChatId === chatId) {
          set({ subscribedChatId: null, chatConnectionStatus: "disconnected" });
        }
        // A viewer who lost a shared chat (made private, deleted, removed
        // from the org) learns it here: the server re-checks the open stream
        // on an interval and refuses the resubscribe.
        leaveSharedChat(chatId);
      },
    },
    // The global user stream includes every project.
    undefined,
  );
  return chatStream;
}

// What the app holds of an update's chat and project, for the org filter.
const cachedOrgs: OrgLookup = {
  chatOrg: (chatId) => getChatFromCache(chatId)?.orgId || undefined,
  projectOrg: (projectId) => getCachedProjects().find((p) => p.id === projectId)?.org_id,
};

// Route user updates to the stores and caches they patch. Shared by the user
// stream and the chat stream's forwarded updates.
/**
 * The user updates a chat stream forwards, split by whose they are. On
 * someone else's chat the stream sends a member at reply or manage that
 * chat's activity and nothing else (the owner's user updates are theirs;
 * handlers/streaming member_activity.go). It moves the chat's activity alone
 * (memberActivity), never the reader's own lists, Inbox or notifications;
 * anything else about such a chat is dropped. The rest are the reader's own.
 */
export function splitMemberActivity(updates: UserUpdate[]): { own: UserUpdate[]; memberActivity: UserUpdate[] } {
  const own: UserUpdate[] = [];
  const memberActivity: UserUpdate[] = [];
  for (const update of updates) {
    if (!update.chat_id || !getChatFromCache(update.chat_id)?.viewerAccess) own.push(update);
    else if (update.update_type === UserUpdateType.CHAT_ACTIVITY_CHANGED) memberActivity.push(update);
  }
  return { own, memberActivity };
}

function routeUserUpdates(
  updates: UserUpdate[],
  set: StoreSet,
): void {
  const activeOrgId = getActiveOrgId();
  const openChatId = useChatStore.getState().activeChatId;
  for (const update of updates) {
    // The app shows one org at a time; the stream carries every org the
    // person is in. Another org's update reaches nothing: its chats are not
    // in the lists, and it raises no notification. The cursor still moves
    // past it (handleUpdate), and a switch re-reads the lists.
    if (isOtherOrgUpdate(update, activeOrgId, cachedOrgs, openChatId)) continue;

    // The Runs list holds chats the sidebar's cache patches never reach
    // (automation and agent-started runs), so a change to any run marks it
    // stale. Only observed lists refetch; an unopened Runs page costs nothing.
    // Coalesced: a busy run or a reconnect replay is one refetch, not one per
    // update (streamInvalidation).
    if (runsInvalidatingUpdate(update.update_type)) {
      streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.runs, runsMovedBy(update));
    }
    // A fire that launched a run moves its automation's last event, health
    // and next fire; the update names no trigger, so every mounted trigger
    // read is marked stale, coalesced the same way.
    if (triggersInvalidatingUpdate(update.update_type)) {
      streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.triggers);
    }
    // The Inbox (and its nav badge) spans every chat, so it is marked stale
    // too. Only observed queries refetch, coalesced the same way.
    if (inboxInvalidatingUpdate(update.update_type, update.data)) {
      streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.inbox);
    }

    // Route updates to appropriate stores
    switch (update.update_type) {
      case UserUpdateType.CHAT_STATE_CHANGE:
        handleChatStateChange(update);
        break;
      case UserUpdateType.CHAT_CONFIG_CHANGED:
        handleChatConfigChanged(update);
        break;
      case UserUpdateType.CHAT_CREATED:
        handleChatCreated(update);
        break;
      case UserUpdateType.CHAT_TITLE_CHANGED:
        handleChatTitleChanged(update);
        break;
      case UserUpdateType.CHAT_DELETED:
        handleChatDeleted(update);
        break;
      case UserUpdateType.PROCESS_STARTED:
        handleProcessStarted(update);
        break;
      case UserUpdateType.PROCESS_COMPLETED:
        handleProcessCompleted(update);
        break;
      case UserUpdateType.PROCESS_FAILED:
        handleProcessFailed(update);
        break;
      case UserUpdateType.PROCESS_PORT_CHANGED:
        handleProcessPortChanged(update);
        break;
      case UserUpdateType.CHAT_ACTIVITY_CHANGED:
        handleChatActivityChanged(update);
        break;
      case UserUpdateType.REFETCH:
        handleRefetch(update);
        break;
      case UserUpdateType.NOTIFICATION:
        handleNotification(update);
        break;
      case UserUpdateType.WORKFLOW_DRAFT_UPDATED: {
        const data = typeof update.data === "string" ? JSON.parse(update.data) : update.data;
        const draftId = (data?.draft_id as string | undefined) || update.entity_id;
        if (draftId) {
          publishDraftUpdate({
            draftId,
            slug: (data?.slug as string | undefined) ?? "",
            version: Number(data?.version ?? 0),
            ...(data?.deleted === true ? { deleted: true } : {}),
          });
        }
        // Every draft write announces itself here, whoever made it (an
        // agent's tool call, another tab): the workflow reads (and the
        // preset lists matched against a workflow's inputs) go stale.
        // Coalesced, since an agent editing a draft writes it in bursts.
        streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.workflows);
        streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.presets);
        break;
      }
      case UserUpdateType.DAEMON_HEARTBEAT: {
        const data = typeof update.data === "string" ? JSON.parse(update.data) : update.data;
        if (data?.last_heartbeat) {
          const ts = data.last_heartbeat as number;
          set({ daemonLastSeen: ts });
          setDaemonLastSeen(ts);
        }
        if (data?.daemon_id) {
          noteDaemonHeartbeat(data.daemon_id as string);
          // Proof the daemon is attached right now: a cached list that
          // says otherwise is re-read (throttled).
          reconcileDaemonHeartbeat(queryClient, data.daemon_id as string, Date.now(), data.health_state);
        }
        // detected_ports is present (possibly empty) on real heartbeats and
        // absent on synthetic connection events — only update when carried,
        // so a reconnect blip doesn't clear a still-valid port set.
        if (data?.daemon_id && Array.isArray(data.detected_ports)) {
          const daemonId = data.daemon_id as string;
          const ports = (data.detected_ports as number[]).filter((p) => Number.isFinite(p));
          set((state) => {
            const prev = state.daemonDetectedPorts[daemonId];
            if (prev && prev.length === ports.length && prev.every((p, i) => p === ports[i])) {
              return state; // unchanged — avoid re-render churn every 15s
            }
            return { daemonDetectedPorts: { ...state.daemonDetectedPorts, [daemonId]: ports } };
          });
        }
        // OOM kills are cumulative on the daemon, so a heartbeat without
        // them (a machine that has had none) leaves the store alone.
        const kills = data?.daemon_id ? heartbeatOomKills(data) : undefined;
        if (kills) {
          const daemonId = data.daemon_id as string;
          set((state) => {
            const prev = state.daemonProcessOomKills[daemonId];
            if (prev && prev.count === kills.count && prev.lastAtMs === kills.lastAtMs) {
              return state;
            }
            return { daemonProcessOomKills: { ...state.daemonProcessOomKills, [daemonId]: kills } };
          });
        }
        try { getEventBus().emit("daemon:heartbeat"); } catch { /* bus not ready */ }
        break;
      }
      default:
        logger.debug(`${LOG_PREFIX} Unhandled update type: ${update.update_type}`);
    }
  }
}

// ============================================
// Update Handlers
// ============================================

function parseChatState(state: unknown): ChatState {
  if (typeof state === "number") {
    return state as ChatState;
  }
  if (typeof state !== "string") {
    return ChatState.IDLE;
  }

  switch (state.toLowerCase()) {
    case "idle":
      return ChatState.IDLE;
    case "archived":
      return ChatState.ARCHIVED;
    default:
      return ChatState.IDLE;
  }
}


/**
 * The chat_state_changed reason of an automation run archiving itself on
 * success (internal/workflow/runtime/activities/handlers ReasonAutomationSucceeded).
 */
export const AUTOMATION_SUCCEEDED_REASON = "automation_succeeded";

function handleChatStateChange(update: UserUpdate) {
  const { chat_id } = update;
  if (!chat_id) return;

  const projectId =
    update.project_id || useProjectStore.getState().currentProject?.id;

  const data = update.data as {
    state: string;
    previous_state: string;
    reason: string;
    title?: string;
  };

  logger.debug(`${LOG_PREFIX} Chat state change`, {
    chatId: chat_id.slice(0, 8),
    from: data.previous_state,
    to: data.state,
    reason: data.reason,
  });

  const nextState = parseChatState(data.state);
  const previousState = parseChatState(data.previous_state);
  const isBecomingArchived =
    nextState === ChatState.ARCHIVED && previousState !== ChatState.ARCHIVED;
  const isBeingRestored =
    previousState === ChatState.ARCHIVED && nextState !== ChatState.ARCHIVED;

  // Handle archive transition
  if (isBecomingArchived) {
    useActivityStore.getState().removeActivity(chat_id);
    logger.info(`${LOG_PREFIX} Chat archived: ${chat_id.slice(0, 8)}`);
    applyChatPatch(projectId, chat_id, { state: nextState });
    // The archived list needs a refetch — we can't construct an ArchivedChat
    // row. Coalesced: every successful automation run archives itself.
    streamInvalidation.invalidate(chatServiceKeys.archivedChat);

    // An automation run that finished successfully archives itself. Nobody
    // put it away, so whoever is watching it finish stays on it, with its
    // messages: it is still their open run, and it was never a sidebar row.
    if (data.reason === AUTOMATION_SUCCEEDED_REASON) return;

    // Archiving the chat the user is currently viewing has to move them off it:
    // it just left the sidebar, and the eviction below drops the messages the
    // open ChatInterface is rendering. Falling back to the new-chat view (rather
    // than the next queued chat) keeps this identical to archiving a workspace.
    const chatStore = useChatStore.getState();
    if (chatStore.activeChatId === chat_id) {
      const archivedChat = getChatFromCache(chat_id);
      chatStore.clearCurrentChat(
        update.worktree_id ?? archivedChat?.worktreeId ?? null
      );
      void useChatNavigationStore.getState().removeFromQueue(chat_id);
    }

    // Release the chat's retained memory (messages cache is gcTime: Infinity).
    // Safe on archive: restoring re-seeds via the useMessages queryFn plus the
    // fresh stream snapshot on re-subscribe.
    chatStore.evictChat(chat_id);
    return;
  }

  // Handle restore transition
  if (isBeingRestored) {
    logger.info(`${LOG_PREFIX} Chat restored: ${chat_id.slice(0, 8)}`);
    applyChatPatch(projectId, chat_id, { state: nextState });
    streamInvalidation.invalidate(chatServiceKeys.archivedChat);
    return;
  }

  // Normal state change (not archive/restore): update chat state (and the
  // unread flag when present) in place. Activity (workflow running) is
  // tracked separately via activityStore.
  const unread = (data as { unread?: boolean }).unread;
  applyChatPatch(projectId, chat_id, {
    state: nextState,
    ...(unread !== undefined ? { unread } : {}),
  });

  if (unread !== undefined) {
    // If unread=true and user is viewing this chat, auto-dismiss (fire-and-forget)
    const isViewingThisChat = useChatStore.getState().activeChatId === chat_id;
    const notificationStore = useNotificationStore.getState();
    const shouldNotifyEvenWhenViewing = notificationStore.notifyAlways;

    if (unread && isViewingThisChat && !shouldNotifyEvenWhenViewing) {
      logger.debug(`${LOG_PREFIX} Auto-dismissing unread - user is viewing chat: ${chat_id.slice(0, 8)}`);
      void useChatStore.getState().dismissChat(chat_id);
      return;
    }
  }

  // Show OS notification if unread and user isn't actively viewing this chat
  if (unread === true && (data.reason === 'workflow_completed' || data.reason === 'workflow_failed' || data.reason === 'approval_required')) {
    // Skip notifications for events that happened before the app started
    // This prevents notifications from firing for replayed historical events
    const eventTime = new Date(update.created_at).getTime();
    if (eventTime < appStartTime) {
      logger.debug(`${LOG_PREFIX} Skipping notification for old event: ${chat_id.slice(0, 8)}`, {
        eventTime: new Date(eventTime).toISOString(),
        appStartTime: new Date(appStartTime).toISOString(),
      });
      return;
    }

    // Replay dedup: gap-resyncs re-deliver recent updates from the DB. State
    // patching is idempotent, but a notification must fire at most once.
    if (update.id) {
      if (notifiedUpdateIds.has(update.id)) {
        logger.debug(`${LOG_PREFIX} Skipping duplicate notification (replayed update)`, {
          updateId: update.id,
        });
        return;
      }
      if (notifiedUpdateIds.size >= NOTIFIED_UPDATE_IDS_MAX) {
        notifiedUpdateIds.clear();
      }
      notifiedUpdateIds.add(update.id);
    }

    logger.info(`${LOG_PREFIX} Processing notification request`, {
      chatId: chat_id.slice(0, 8),
      reason: data.reason,
      state: data.state,
    });
    
    // Check if we should show notification (use sync version for reliability)
    // The sync version will work even if store isn't fully initialized
    const currentChatStore = useChatStore.getState();
    const activeChatId = currentChatStore.activeChatId;
    const isViewingThisChat = activeChatId === chat_id;
    
    const notificationStore = useNotificationStore.getState();
    const notifyAlways = notificationStore.notifyAlways;
    const directPermission = getNotificationPermission();

    // Show notification if permission is granted and (not viewing chat OR notifyAlways is enabled)
    if (directPermission === "granted" && (!isViewingThisChat || notifyAlways)) {
      // Get the chat title from the update or from the chat cache
      const chat = getChatFromCache(chat_id);
      const chatTitle = data.title || chat?.title || '';
      
      // Show notification with sound
      const soundOptions = getNotificationSoundOptions();
      const navigateToChat = async (id: string) => {
        // The click owns the intent, not the later completion of GetChat.
        const isCurrent = beginWorkspaceOpen();
        try {
          const chatStore = useChatStore.getState();
          
          // Check if we're already viewing this chat - if so, just focus the window, don't navigate
          const currentActiveChatId = chatStore.activeChatId;
          if (currentActiveChatId === id || currentActiveChatId === chat_id) {
            logger.debug(`${LOG_PREFIX} Already viewing this chat, skipping navigation - just focusing window`, {
              chatId: id.slice(0, 8),
            });
            // Just focus the window, no need to navigate
            if (typeof window !== "undefined") {
              window.focus();
            }
            return;
          }
          
          logger.warn(`${LOG_PREFIX} 🚀🚀🚀 NAVIGATING TO CHAT FROM NOTIFICATION 🚀🚀🚀`, {
            chatId: id.slice(0, 8),
            timestamp: new Date().toISOString(),
          });
          
          // Find the chat object in the React Query cache
          let chat = getChatFromCache(id);
          if (!chat) {
            // An automation-launched chat is never in the sidebar list, so
            // fetch it by id.
            chat = await resolveChat(id);
            if (!isCurrent()) return;
            if (!chat) {
              logger.error(`${LOG_PREFIX} Chat not found: ${id.slice(0, 8)}`);
              return;
            }
          }

          // Continue the click's intent through project/workspace resolution.
          // A superseded open must never be forced back into selection.
          await openChat(chat, isCurrent);
          if (!isCurrent()) return;
          
          // Verify it worked
          const finalActiveChatId = useChatStore.getState().activeChatId;
          logger.warn(`${LOG_PREFIX} ✅✅✅ NAVIGATION COMPLETE ✅✅✅`, {
            targetChatId: id.slice(0, 8),
            finalActiveChatId: finalActiveChatId?.slice(0, 8),
            success: finalActiveChatId === id || finalActiveChatId === chat.id,
          });
          
          // Force window focus one more time after navigation
          if (typeof window !== "undefined") {
            setTimeout(() => {
              window.focus();
            }, 100);
          }
        } catch (error) {
          logger.error(`${LOG_PREFIX} ❌❌❌ ERROR NAVIGATING TO CHAT ❌❌❌`, {
            chatId: id.slice(0, 8),
            error,
            stack: error instanceof Error ? error.stack : undefined,
          });
        }
      };
      
      if (data.reason === 'approval_required') {
        showApprovalRequiredNotification(chat_id, chatTitle, navigateToChat, soundOptions);
      } else if (data.reason === 'workflow_failed') {
        showWorkflowFailedNotification(chat_id, chatTitle, navigateToChat, soundOptions);
      } else {
        showWorkflowCompletionNotification(chat_id, chatTitle, navigateToChat, soundOptions);
      }
      
      logger.info(`${LOG_PREFIX} Notification shown for chat: ${chat_id.slice(0, 8)} (${data.reason})`);
    } else {
      logger.debug(`${LOG_PREFIX} Skipping notification (viewing chat or disabled): ${chat_id.slice(0, 8)}`);
    }
  }
}

function handleChatConfigChanged(update: UserUpdate) {
  const { chat_id } = update;
  if (!chat_id) return;

  const data = update.data as {
    workflow_name?: string | null;
    state?: string;
    title?: string;
    // SetChatDaemon: "Connect a machine" clears no_machine in the same write.
    active_daemon_id?: string;
    no_machine?: boolean;
    selection?: SelectionPayload;
    // MoveChatToProject: the chat moved to project_id, onto its main checkout.
    project_id?: string;
    worktree_id?: string;
    // AttachProjectToChat / DetachProjectFromChat: the projects attached now.
    attached_project_ids?: string[];
    updated_at: string;
  };

  logger.debug(`${LOG_PREFIX} Chat config changed`, {
    chatId: chat_id.slice(0, 8),
    workflow_name: data.workflow_name,
  });

  const projectId =
    update.project_id || useProjectStore.getState().currentProject?.id;

  // The composer's server-side selection changed (another device, or a model
  // the server moved): the composer on this device adopts it.
  if (data.selection) {
    const incoming = selectionFromPayload(data.selection);
    if (isNewerSelection(queryClient.getQueryData<ChatSelection | null>(chatKeys.selection(chat_id)), incoming)) {
      setChatSelection(chat_id, incoming);
    }
  }

  const patch: Partial<Chat> = {};
  if (data.workflow_name !== undefined) {
    patch.workflowName = data.workflow_name ?? undefined;
  }
  if (data.title !== undefined) {
    patch.title = data.title;
  }
  if (data.state !== undefined) {
    patch.state = parseChatState(data.state);
  }
  if (data.no_machine !== undefined) {
    patch.noMachine = data.no_machine;
  }
  if (data.active_daemon_id !== undefined) {
    patch.activeDaemonId = data.active_daemon_id || undefined;
  }
  const moved = !!data.project_id;
  if (data.project_id) {
    patch.projectId = data.project_id;
  }
  if (data.worktree_id) {
    patch.worktreeId = data.worktree_id;
    // The workspace summary named the old project's workspace; the refetch
    // below brings the new one.
    patch.worktree = undefined;
  }
  // applyChatPatch also updates the Zustand map — ChatInput preset restore
  // reads workflowName/selectedPresets from the Zustand map, not React Query.
  applyChatPatch(projectId, chat_id, patch);
  // A moved chat leaves one project's list and joins another's; a chat bound
  // to a new workspace in place (a group chat's primary got its branch
  // mid-run) is listed under it, with the summary the patch cleared.
  const reboundTo = moved ? undefined : data.worktree_id;
  if (moved || reboundTo) {
    streamInvalidation.invalidate(chatKeys.lists());
  }
  // The open chat's workspace views (the file tree among them) follow it.
  if (reboundTo && useChatStore.getState().activeChatId === chat_id) {
    void followOpenChatWorkspace(chat_id, reboundTo).catch((error: unknown) =>
      logger.warn(`${LOG_PREFIX} Could not follow the open chat into its new workspace`, { chatId: chat_id.slice(0, 8), error }),
    );
  }
  // Its projects changed (attached, detached, or a new primary): the
  // composer's chips re-read them (hooks/useChatProjects).
  if (moved || data.attached_project_ids !== undefined) {
    // Under the registered chatService root (STREAM_INVALIDATED_SCOPES).
    streamInvalidation.invalidate(chatServiceKeys.listChatProjects({ chatId: chat_id }));
  }
}

function handleChatCreated(update: UserUpdate) {
  const data = update.data as {
    chat_id: string;
    title: string;
    project_id?: string;
    worktree_id?: string;
  };

  logger.debug(`${LOG_PREFIX} New chat created`, {
    chatId: data.chat_id?.slice(0, 8),
    title: data.title,
  });

  // The event payload is partial (chat_id/title/project_id/worktree_id only);
  // upserting a fabricated Chat row would render a broken sidebar entry, so
  // refetch the list instead. Coalesced: an automation-heavy user creates
  // chats in bursts, and a reconnect replays them. One ListChats per update
  // sent 1,391 ListChats in a minute from one client (prod, 2026-10-29),
  // filled the api-server's database pool and made every chat open in that
  // window wait (GetChat p50 67ms outside those minutes, 2.3s inside).
  streamInvalidation.invalidate(chatKeys.lists());
}

function handleChatTitleChanged(update: UserUpdate) {
  const { chat_id } = update;
  if (!chat_id) return;

  const data = update.data as {
    title: string;
    previous_title?: string;
  };

  logger.debug(`${LOG_PREFIX} Chat title changed`, {
    chatId: chat_id.slice(0, 8),
    title: data.title,
  });

  const projectId =
    update.project_id || useProjectStore.getState().currentProject?.id;
  applyChatPatch(projectId, chat_id, { title: data.title });
  streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.runs, childRunsListing(chat_id));
}

function handleChatDeleted(update: UserUpdate) {
  const { chat_id } = update;
  if (!chat_id) return;

  logger.debug(`${LOG_PREFIX} Chat deleted`, {
    chatId: chat_id.slice(0, 8),
  });

  // Remove stale activity entry
  useActivityStore.getState().removeActivity(chat_id);

  const projectId =
    update.project_id || useProjectStore.getState().currentProject?.id;
  removeChatFromListCache(projectId, chat_id);
  // Deletes can come from the archived list too — refetch it.
  streamInvalidation.invalidate(chatServiceKeys.archivedChat);
  // Release the chat's retained memory (messages cache is gcTime: Infinity,
  // per-chat Zustand slices have no TTL).
  useChatStore.getState().evictChat(chat_id);
}

// ============================================
// Background Process Handlers
// ============================================

function handleChatActivityChanged(update: UserUpdate) {
  const { chat_id } = update;
  if (!chat_id) return;

  const data = update.data as {
    chat_id: string;
    activity: number;
    working_threads?: number;
    timestamp: string;
  };

  const activity = (data.activity ?? 0) as ChatActivity;
  const workingThreads = data.working_threads ?? 0;

  logger.info(`${LOG_PREFIX} Chat activity changed`, {
    chatId: chat_id.slice(0, 8),
    activity,
    workingThreads,
    seq: update.sequence_number,
  });

  const previousActivity = useActivityStore.getState().activities.get(chat_id);

  // Single source of truth: update the activity store. The event's sequence
  // number decides precedence against list/get snapshot writes — no clocks.
  useActivityStore
    .getState()
    .applyStreamActivity(chat_id, activity, update.sequence_number, workingThreads);

  // The wait's reset time and provider live on the chat, not on the activity
  // event (which carries only the number). A run entering the wait needs them;
  // one that left it must drop them, or a stale "resumes 3:42 PM" outlives it.
  // A wait that re-parks on a new reset re-sends the same activity, so this
  // refetches then too.
  if (activity === ChatActivity.WAITING_FOR_USAGE_LIMIT || previousActivity === ChatActivity.WAITING_FOR_USAGE_LIMIT) {
    queryClient.invalidateQueries({ queryKey: chatKeys.detail(chat_id) });
  }

  // Clear pending approvals when activity goes idle.
  // NOTE: Thread activity is intentionally NOT cleared here. Thread metadata
  // (thread_title, router_decision, spawned_by_node_id) must persist across
  // pause/resume so the timeline can display thread names and routing decisions.
  // The useIsThreadActive hook returns false when the chat is not RUNNING,
  // so threads won't appear as active.
  if (activity === ChatActivity.IDLE) {
    // Approvals are server data in the React Query cache. On IDLE we don't hold
    // the resolved approval objects, so reconcile from the server (a genuine
    // "something changed, refetch" nudge — the one case invalidate is correct).
    // Coalesced: every automation run that finishes goes IDLE, and a replay
    // of them was one ListApprovalsByChat per update.
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.approvals);

    // IDLE is the authoritative "nothing is streaming" signal. Streaming
    // deltas race message finalization on a separate server channel, so a
    // stale tail can rebuild a placeholder AFTER the final message arrived —
    // at the end of a run nothing else would ever clean it up.
    useChatStore.getState().clearStreamingState(chat_id);
  }
}

function handleProcessStarted(update: UserUpdate) {
  const data = update.data as {
    process_id: string;
    command: string;
    working_dir: string;
    status: string;
    start_time: string;
    session_id?: string;
    worktree_id?: string;
    chat_id?: string;
    // The machine the process runs on, when the event names it.
    daemon_id?: string;
    ports?: Array<{ port: number; protocol: string; state: string; address: string }>;
  };

  logger.debug(`${LOG_PREFIX} Process started`, {
    processId: data.process_id.slice(0, 8),
    command: data.command.slice(0, 50),
    worktreeId: data.worktree_id || update.worktree_id,
  });

  // Create a new BackgroundProcess with full data from the event
  const newProcess: BackgroundProcess = {
    id: data.process_id,
    command: data.command,
    status: BackgroundProcessStatus.RUNNING,
    start_time: data.start_time,
    working_dir: data.working_dir,
    session_id: data.session_id || "",
    worktree_id: data.worktree_id || update.worktree_id,
    chat_id: data.chat_id || update.chat_id,
    ports: data.ports,
  };

  upsertBackgroundProcess(newProcess);

  // A worktree-associated process is also a package process.
  const worktreeId = data.worktree_id || update.worktree_id;
  if (worktreeId) {
    upsertPackageProcess({
      id: data.process_id,
      command: data.command,
      status: BackgroundProcessStatus.RUNNING,
      worktree_id: worktreeId,
      working_dir: data.working_dir,
      start_time: data.start_time || new Date().toISOString(),
      daemon_id: data.daemon_id || undefined,
    });
  }

  try { getEventBus().emit("process:updated", { processId: data.process_id, status: "running" }); } catch {}
}

function handleProcessCompleted(update: UserUpdate) {
  const data = update.data as {
    process_id: string;
    command: string;
    working_dir: string;
    status: string;
    exit_code?: number;
    start_time: string;
    end_time?: string;
    session_id?: string;
    worktree_id?: string;
    chat_id?: string;
    // The machine the process runs on, when the event names it.
    daemon_id?: string;
    ports?: Array<{ port: number; protocol: string; state: string; address: string }>;
  };

  logger.info(`${LOG_PREFIX} Process completed`, {
    processId: data.process_id.slice(0, 8),
    exitCode: data.exit_code,
    command: data.command?.slice(0, 30),
  });

  updateProcessStatus(update, data, BackgroundProcessStatus.COMPLETED);

  try { getEventBus().emit("process:updated", { processId: data.process_id, status: "completed" }); } catch {}
}

function handleProcessFailed(update: UserUpdate) {
  const data = update.data as {
    process_id: string;
    command: string;
    working_dir: string;
    status: string;
    exit_code?: number;
    start_time: string;
    end_time?: string;
    session_id?: string;
    worktree_id?: string;
    chat_id?: string;
    // The machine the process runs on, when the event names it.
    daemon_id?: string;
    ports?: Array<{ port: number; protocol: string; state: string; address: string }>;
  };

  logger.info(`${LOG_PREFIX} Process failed`, {
    processId: data.process_id.slice(0, 8),
    status: data.status,
    exitCode: data.exit_code,
    command: data.command?.slice(0, 30),
  });

  // Backend sends "killed" status as a "failed" event
  const status =
    data.status === "killed"
      ? BackgroundProcessStatus.KILLED
      : BackgroundProcessStatus.FAILED;
  updateProcessStatus(update, data, status);

  try { getEventBus().emit("process:updated", { processId: data.process_id, status: data.status === "killed" ? "killed" : "failed" }); } catch {}
}

function handleProcessPortChanged(update: UserUpdate) {
  const data = update.data as {
    process_id: string;
    ports?: Array<{ port: number; protocol: string; state: string; address: string }>;
  };

  logger.info(`${LOG_PREFIX} Process port changed`, {
    processId: data.process_id.slice(0, 8),
    portCount: data.ports?.length || 0,
  });

  patchBackgroundProcessPorts(data.process_id, data.ports);

  try { getEventBus().emit("process:updated", { processId: data.process_id, status: "port_changed" }); } catch {}
}

function updateProcessStatus(
  update: UserUpdate,
  data: {
    process_id: string;
    command: string;
    working_dir: string;
    status: string;
    exit_code?: number;
    start_time: string;
    end_time?: string;
    session_id?: string;
    worktree_id?: string;
    chat_id?: string;
    daemon_id?: string;
    ports?: Array<{ port: number; protocol: string; state: string; address: string }>;
  },
  status: BackgroundProcess["status"]
) {
  // Build the full process object for upsert
  const fullProcess: BackgroundProcess = {
    id: data.process_id,
    command: data.command,
    status,
    start_time: data.start_time,
    end_time: data.end_time,
    exit_code: data.exit_code,
    working_dir: data.working_dir,
    session_id: data.session_id || "",
    worktree_id: data.worktree_id || update.worktree_id,
    chat_id: data.chat_id || update.chat_id,
    ports: data.ports,
  };

  upsertBackgroundProcess(fullProcess);
  upsertPackageProcess({
    id: data.process_id,
    command: data.command,
    status,
    worktree_id: data.worktree_id || update.worktree_id,
    working_dir: data.working_dir,
    start_time: data.start_time,
    end_time: data.end_time,
    exit_code: data.exit_code,
    daemon_id: data.daemon_id || undefined,
  });
}

/**
 * Handle USER_UPDATE_TYPE_NOTIFICATION events from the user stream.
 *
 * Today this only carries reason: "daemon_command_failed" — the failure
 * counterpart of the file_tree refetch a successful git.clone emits. A
 * clone dispatched via the pending-command queue (control-plane's CloneRepo
 * enqueues and returns immediately; see gitcredential.svc.Clone) has no
 * RPC response to fail on the client's original call, so this row —
 * replayed on reconnect just like any other user_update — is the only
 * place a background clone failure becomes visible at all.
 */
function handleNotification(update: UserUpdate) {
  const data = update.data as { reason?: string; command_type?: string; error?: string } | undefined;
  if (data?.reason === "daemon_command_failed") {
    const label = data.command_type === "git.clone" ? "Clone" : (data.command_type ?? "Command");
    toast.error(`${label} failed: ${data.error ?? "unknown error"}`);
    return;
  }
  logger.debug(`${LOG_PREFIX} Unhandled notification reason`, { data });
}

/**
 * Handle refetch events from the user stream.
 * Routes to the refetchStore which notifies subscribed components.
 */
function handleRefetch(update: UserUpdate) {
  const rawType = update.data?.type as string | undefined;
  if (rawType === "daemons") {
    // A daemon attached, detached or changed lifecycle phase. This is what
    // keeps the daemon list fresh; there is no fast poll behind it.
    invalidateDaemonList(queryClient);
    return;
  }
  if (rawType === "daemon_local_models") {
    // A daemon's local model inventory changed: the Local models section
    // reads it from the daemon list, and the picker lists the models.
    invalidateDaemonList(queryClient);
    void useGlobalDataStore.getState().refetchModels();
    return;
  }
  if (rawType === "project_org_moved") {
    // A project moved to another org with its chats, runs and triggers: every
    // list that follows the active org is stale, in both orgs.
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.projects);
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.chats);
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.runs);
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.triggers);
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.inbox);
    return;
  }
  const refetchType = rawType as RefetchType | undefined;
  if (!refetchType) {
    logger.warn(`${LOG_PREFIX} Received refetch event with no type`, { data: update.data });
    return;
  }
  if (refetchType === "file_tree") {
    // A queued clone landed on a daemon: its project_daemons row is settled
    // (and the project's forge name is read next), so every project read is
    // stale. Coalesced, like the other stream-driven list refetches.
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.projects);
  }
  if (refetchType === "config_health") {
    // ConfigHealthIndicator reads GetConfigHealth through the generated hook,
    // and MCP server health is part of config health.
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.settings);
    streamInvalidation.invalidate(STREAM_INVALIDATED_SCOPES.mcp);
  }
  // refetchStore subscribers (useRepoChanges, useFileTreePushRefresh).
  const filesOnly = update.data?.files_only;
  triggerRefetch(refetchType, update.entity_id, {
    projectId: update.project_id || undefined,
    filesOnly: typeof filesOnly === "boolean" ? filesOnly : undefined,
  });

  // Also emit via event bus
  try {
    const eventMap: Record<string, keyof import("../lib/events").EventMap> = {
      worktree_changes: "refetch:worktreeChanges",
      workflow_executions: "refetch:workflowExecutions",
      config_health: "refetch:configHealth",
      plan_tasks: "refetch:planTasks",
      file_tree: "refetch:fileTree",
    };
    const eventName = eventMap[refetchType];
    if (eventName) {
      getEventBus().emit(eventName, { entityId: update.entity_id });
    }
  } catch {}
}

// Break the circular dependency: chatStore needs to call globalUpdatesStore
// methods, but can't import it directly. This registers the reference.
initGlobalUpdatesStoreRef({ useGlobalUpdatesStore } as typeof import("./globalUpdatesStore"));