import { useCallback } from "react";
import {
  useQuery,
  useMutation,
  useQueryClient,
  type QueryClient,
} from "@tanstack/react-query";
import type { Message } from "../api/client";
import { keepHeldBodies } from "@reliantlabs/sdk/client";
import { queryClient } from "../lib/query-client";
import { logger } from "../lib/logger";
import { reportError } from "../lib/errorReporting";
import { isLocalOnlyMessageId } from "../lib/pendingSends";
import { recordToolResults } from "../lib/toolResultSink";
import { hasSeveralHumanAuthors } from "../lib/messageAuthors";
import { chatKeys, seedChatDetail } from "./chat-queries";
import * as chatActions from "./chat-actions";

// ── Query key factory ───────────────────────────────────────────────────────

export const messageKeys = {
  all: ["messages"] as const,
  list: (chatId: string) => [...messageKeys.all, "list", chatId] as const,
  // `recent` is part of the key: a spawn preview's few messages and the thread
  // view's page are different reads, and one must never be served as the other.
  // Without it, the key is the prefix of every cached read of the thread.
  thread: (chatId: string, threadId: string, recent?: number) =>
    recent
      ? ([...messageKeys.all, "thread", chatId, threadId, recent] as const)
      : ([...messageKeys.all, "thread", chatId, threadId] as const),
};

// ── Message-list cache (the single source of truth for a chat's messages) ────
//
// messageKeys.list(chatId) stores the ENVELOPE returned by
// chatActions.listMessages — { messages, hasMore, oldestSeq } — NOT
// a bare array (mirrors the chat-list cache pattern in chat-queries.ts).
// Readers select `.messages`; the chat stream patches `.messages` live via the
// helpers below (setQueryData, never invalidate/refetch) so the render path
// stays live without a round-trip.
//
// The metadata fields are load-bearing, not decorative: the initial snapshot is
// BOUNDED to the newest N messages, so `hasMore`/`oldestSeq` are what makes
// the rest of a long chat reachable. They are written from real server values
// (setMessagesMetaInCache from the snapshot's pagination info,
// prependMessagesCache from a paged fetch) and merely PRESERVED across the
// message-only patches the stream issues.

export type MessageListResult = {
  messages: Message[];
  /**
   * The chat snapshot's message count, when one has arrived. Nothing pages by
   * it (hasMore and oldestSeq are the cursor), and listMessages asks the
   * server for none.
   */
  total?: number;
  hasMore: boolean;
  oldestSeq: number;
};

/**
 * Partial envelope metadata a writer can assert. Every field is optional:
 * omitting one means "keep/derive", which is what lets the high-frequency
 * stream patches (which know nothing about pagination) leave it alone.
 */
export type MessageListMeta = {
  total?: number;
  hasMore?: boolean;
  oldestSeq?: number;
};

const EMPTY_MESSAGES: Message[] = [];

/**
 * Default bound for a cold-start message fetch. Matches the server's snapshot
 * bound so a cold cache and a stream snapshot seed the same slice — without it
 * the queryFn issues an UNBOUNDED listMessages and re-creates the whole-history
 * payload problem the bounded snapshot exists to solve.
 */
export const DEFAULT_RECENT_MESSAGES = 200;

/**
 * Minimum seq across a message list, as a plain number (Message.seq is a
 * bigint). Returns 0 for an empty list — the same "unknown" sentinel the server
 * uses for oldest_seq. Messages without a seq (0) are skipped: they carry no
 * position, and counting one would make the paging cursor 0, which ends
 * scroll-back for good.
 *
 * seq is a chat-global total order, so this is exactly "the oldest message" in
 * display order, and exactly what the paging RPC wants: the server filters with
 * `seq < before_seq`, so the minimum cached seq is the correct high-water mark
 * for "everything below this is not loaded yet".
 */
export function oldestSeqOf(messages: Message[]): number {
  let oldest = 0;
  for (const message of messages) {
    const seq = Number(message.seq ?? 0);
    if (seq <= 0) continue;
    if (oldest === 0 || seq < oldest) oldest = seq;
  }
  return oldest;
}

// Message reads must NOT be clobbered by background refetches. The messages
// cache is kept live from the chat stream (snapshot on subscribe / reconnect,
// incremental thereafter), so the queryFn is only an initial seed for a cold
// chat — the stream is the real update channel. These options mirror the old
// Zustand semantics exactly:
//   - staleTime Infinity: never auto-refetch. A window-focus or tab-switch
//     remount must not fire a raw listMessages fetch that would overwrite the
//     normalized/sorted array the stream and loadMessages write.
//   - gcTime Infinity: never garbage-collect. Zustand kept every chat's
//     messages until reset(); an unviewed chat must stay instantly available
//     on tab-switch-back (freed by clearAllMessagesCache on reset/logout).
//   - refetchOnWindowFocus false: belt-and-suspenders with staleTime.
export const messageListQueryOptions = {
  staleTime: Infinity,
  gcTime: Infinity,
  refetchOnWindowFocus: false as const,
} as const;

// Metadata precedence: an explicitly asserted field wins, then the previous
// envelope's value, then a value derived from `messages`.
//
// The derived fallbacks are deliberately conservative about hasMore. A
// stream-seeded envelope has no `prev`, and the snapshot that seeds it is
// BOUNDED (newest N messages) — so defaulting hasMore to false would have the
// cache actively assert "this is the complete history" for a truncated chat,
// which is how older messages become unreachable. Callers that know the truth
// (the snapshot's pagination info, a paged fetch's response) pass `meta`.
function makeMessageEnvelope(
  messages: Message[],
  prev?: MessageListResult,
  meta?: MessageListMeta
): MessageListResult {
  return {
    messages,
    total: meta?.total ?? prev?.total ?? messages.length,
    hasMore: meta?.hasMore ?? prev?.hasMore ?? false,
    oldestSeq:
      meta?.oldestSeq ?? prev?.oldestSeq ?? oldestSeqOf(messages),
  };
}

/**
 * Read a chat's messages from the cache (imperative, non-reactive).
 * Returns a stable empty array when the chat has no cache entry.
 */
export function getMessagesFromCache(chatId: string): Message[] {
  return (
    queryClient.getQueryData<MessageListResult>(messageKeys.list(chatId))
      ?.messages ?? EMPTY_MESSAGES
  );
}

/**
 * Whether a message-list cache entry exists for this chat. Presence is the
 * per-chat "initialized / loaded once" marker (mirrors the old
 * chatStore.messages[chatId] !== undefined init marker).
 */
export function hasMessagesCache(chatId: string): boolean {
  return (
    queryClient.getQueryData(messageKeys.list(chatId)) !== undefined
  );
}

/**
 * Read a chat's pagination metadata from the cache (imperative, non-reactive).
 * Returns undefined when the chat has no cache entry — "we have never loaded
 * this chat", which is distinct from "loaded and there is nothing older".
 */
export function getMessagesMetaFromCache(
  chatId: string
): MessageListMeta | undefined {
  const envelope = queryClient.getQueryData<MessageListResult>(
    messageKeys.list(chatId)
  );
  if (!envelope) return undefined;
  return {
    total: envelope.total,
    hasMore: envelope.hasMore,
    oldestSeq: envelope.oldestSeq,
  };
}

/**
 * Replace a chat's messages in the cache. Envelope metadata is preserved
 * unless `meta` asserts otherwise — pass it whenever the caller has real
 * server-supplied pagination info (e.g. a snapshot), so the cache stops
 * guessing. Creates the entry if absent (used to seed the init marker +
 * snapshot).
 */
export function setMessagesInCache(
  chatId: string,
  messages: Message[],
  meta?: MessageListMeta
): void {
  queryClient.setQueryData<MessageListResult>(
    messageKeys.list(chatId),
    (prev) => makeMessageEnvelope(messages, prev, meta)
  );
}

/**
 * Update only a chat's pagination metadata, leaving `messages` untouched.
 *
 * This is the write path for the snapshot's pagination info, which arrives on
 * its own stream callback (onChatPaginationInfo) separately from the snapshot
 * messages. Creating the entry here would seed a message-less envelope and
 * falsely trip the hasMessagesCache "initialized" marker, so this is a no-op
 * when the chat has no entry yet — the metadata comes back on the next
 * snapshot, and until then there is nothing rendered to page back from.
 */
export function setMessagesMetaInCache(
  chatId: string,
  meta: MessageListMeta
): void {
  queryClient.setQueryData<MessageListResult>(
    messageKeys.list(chatId),
    (prev) => {
      if (!prev) return prev;
      // oldestSeq means "the minimum ordinal we HOLD", so it may only move
      // backward. A reconnect snapshot describes just its bounded newest-N
      // window, but the cache may still hold older pages the user scrolled back
      // to load (mergeMessages preserves them). Taking the snapshot's value
      // verbatim would push the paging cursor forward past that history and
      // make the next page re-fetch messages we already have.
      const clamped: MessageListMeta = { ...meta };
      if (meta.oldestSeq !== undefined) {
        const held = oldestSeqOf(prev.messages);
        clamped.oldestSeq =
          held > 0 ? Math.min(meta.oldestSeq, held) : meta.oldestSeq;
      }
      return makeMessageEnvelope(prev.messages, prev, clamped);
    }
  );
}

/**
 * Prepend a page of OLDER messages to the front of a chat's cached list.
 *
 * Unlike setMessagesInCache this CONCATENATES: the newer messages already in
 * the cache (including live stream writes that landed while the page was in
 * flight) are kept, and only genuinely new ids are added. Ordering is left to
 * sortMessagesForDisplay at the render layer, consistent with mergeMessages.
 *
 * oldestSeq is recomputed from the resulting list rather than trusted from
 * the caller, so the paging high-water mark can only ever move backward.
 */
export function prependMessagesCache(
  chatId: string,
  olderMessages: Message[],
  meta?: MessageListMeta
): void {
  queryClient.setQueryData<MessageListResult>(
    messageKeys.list(chatId),
    (prev) => {
      const existing = prev?.messages ?? EMPTY_MESSAGES;
      const existingIds = new Set(existing.map((m) => m.id));
      const additions = olderMessages.filter((m) => !existingIds.has(m.id));
      const next = [...additions, ...existing];
      return makeMessageEnvelope(next, prev, {
        ...meta,
        oldestSeq: oldestSeqOf(next),
      });
    }
  );
}

/**
 * Functionally update a chat's messages in the cache. The updater receives the
 * current messages (or []) and returns the next array; metadata is preserved.
 */
export function patchMessagesCache(
  chatId: string,
  updater: (messages: Message[]) => Message[],
  meta?: MessageListMeta
): void {
  queryClient.setQueryData<MessageListResult>(
    messageKeys.list(chatId),
    (prev) =>
      makeMessageEnvelope(updater(prev?.messages ?? EMPTY_MESSAGES), prev, meta)
  );
}

/**
 * One thread's cached read: its newest messages, and where the history not
 * loaded yet begins.
 */
export type ThreadMessagesResult = {
  messages: Message[];
  /** The thread has messages below `oldestSeq`. */
  hasMore: boolean;
  /**
   * The scroll-back cursor: the oldest seq a READ of this thread returned.
   * Never derived from `messages`, which streamed messages join too.
   */
  oldestSeq: number;
  /** A scroll-back page is in flight. */
  loadingOlder?: boolean;
};

/** Upsert `incoming` onto `existing` by id; the incoming copy wins. */
function upsertMessagesById(existing: Message[], incoming: Message[]): Message[] {
  const byId = new Map(existing.map((m) => [m.id, m]));
  for (const message of incoming) byId.set(message.id, message);
  return Array.from(byId.values());
}

/**
 * Streamed messages for a thread whose thread-scoped fetch is still in
 * flight, keyed by `${chatId}\u0000${threadId}`.
 *
 * The page a fetch returns was read a moment before it arrives; a live
 * thread's newest message can reach the stream inside that window. With no
 * cache yet the fan-out had nowhere to put it, and the fetch then wrote its
 * older page over the cache — so the message was gone until something else
 * wrote that thread. Buffering it here and merging it into the fetch result
 * closes the window instead of narrowing it. Entries exist only while a fetch
 * for the thread is in flight.
 */
const pendingThreadMessages = new Map<string, Message[]>();
const inFlightThreadKey = (chatId: string, threadId: string) =>
  `${chatId}\u0000${threadId}`;

/**
 * Fan streamed messages out to any thread-scoped caches that are currently
 * live (see useThreadMessages).
 *
 * The stream is the live update channel, and it writes the chat-wide list. A
 * thread-scoped reader would therefore go stale the moment it mattered most —
 * an ONGOING spawn, whose messages are arriving right now. This routes each
 * streamed message to its own thread's cache too.
 *
 * Three rules keep this from re-creating the bug it exists to fix:
 *
 *   - Only ALREADY-EXISTING thread caches are patched. Seeding a thread cache
 *     from a chat-wide payload would fill it with whatever subset of that
 *     thread the chat-wide window happened to carry, and a partial thread that
 *     looks complete is exactly the failure being removed here. A thread cache
 *     is created only by its own thread-scoped fetch. (A thread whose fetch is
 *     in flight has its messages buffered for that fetch to merge.)
 *   - Upsert by id, never replace. The thread-scoped fetch owns the history;
 *     the stream only ever adds to it.
 *   - Nothing below a cache's cursor. A replay can carry messages older than
 *     the page held; added alone they would sit above a gap that reads as
 *     continuous history. Scrolling back loads them with their neighbours.
 *
 * A thread can have several caches — the spawn preview's page and the thread
 * view's — and every one of them is patched.
 */
export function fanOutMessagesToThreadCaches(
  chatId: string,
  messages: Message[]
): void {
  if (messages.length === 0) return;

  const byThread = new Map<string, Message[]>();
  for (const message of messages) {
    const threadId = message.thread;
    if (!threadId) continue;
    const bucket = byThread.get(threadId);
    if (bucket) bucket.push(message);
    else byThread.set(threadId, [message]);
  }

  for (const [threadId, threadMessages] of byThread) {
    const pendingKey = inFlightThreadKey(chatId, threadId);
    const pending = pendingThreadMessages.get(pendingKey);
    if (pending) pending.push(...threadMessages);

    // Prefix match: covers every cached read of the thread.
    const caches = queryClient.getQueriesData<ThreadMessagesResult>({
      queryKey: messageKeys.thread(chatId, threadId),
    });
    for (const [key, data] of caches) {
      if (data === undefined) continue;
      queryClient.setQueryData<ThreadMessagesResult>(key, (prev) =>
        prev && addStreamedMessages(prev, threadMessages)
      );
    }
  }
}

/** Upsert streamed messages into a thread read, leaving out those below its cursor. */
function addStreamedMessages(
  read: ThreadMessagesResult,
  streamed: Message[]
): ThreadMessagesResult {
  const inRange = read.hasMore
    ? streamed.filter((m) => {
        const seq = Number(m.seq ?? 0);
        return seq <= 0 || seq >= read.oldestSeq;
      })
    : streamed;
  if (inRange.length === 0) return read;
  return { ...read, messages: upsertMessagesById(read.messages, inRange) };
}

/**
 * One thread-scoped read: the thread's newest `recent` messages, with any
 * message streamed during the request merged in.
 */
async function fetchThreadMessages(
  chatId: string,
  threadId: string,
  recent: number
): Promise<ThreadMessagesResult> {
  const pendingKey = inFlightThreadKey(chatId, threadId);
  // Two reads of one thread (a preview page and the thread view) can overlap;
  // they share the buffer, and the last one to finish clears it.
  const owner = !pendingThreadMessages.has(pendingKey);
  if (owner) pendingThreadMessages.set(pendingKey, []);
  try {
    const result = await chatActions.listMessages(chatId, { threadId, recent });
    // A spawn thread's messages reach the client only through this read, so
    // its tool results join the index here.
    recordToolResults(chatId, result.messages);
    // The read sends finished calls' bodies elided; a turn this cache holds
    // whole (watched live) keeps its bodies, as the chat's own snapshot does.
    const held = new Map(
      (queryClient.getQueryData<ThreadMessagesResult>(messageKeys.thread(chatId, threadId, recent))?.messages ?? EMPTY_MESSAGES)
        .map((m) => [m.id, m])
    );
    const messages = held.size === 0
      ? result.messages
      : result.messages.map((m) => {
          const prior = held.get(m.id);
          return prior ? keepHeldBodies(prior, m) : m;
        });
    return addStreamedMessages(
      { messages, hasMore: result.hasMore, oldestSeq: result.oldestSeq },
      pendingThreadMessages.get(pendingKey) ?? EMPTY_MESSAGES
    );
  } finally {
    if (owner) pendingThreadMessages.delete(pendingKey);
  }
}

/**
 * Older messages fetched per scroll-back page, of a chat or of one thread.
 * Smaller than the page either opens on (DEFAULT_RECENT_MESSAGES): paging
 * happens while the user is scrolling, so each round-trip is kept cheap.
 */
export const OLDER_MESSAGES_PAGE_SIZE = 100;

/**
 * Scroll-back in one thread: read the page below the cursor and put it above
 * what the thread's read holds. A no-op while a page is in flight or once the
 * thread's start is loaded. A failed page leaves `hasMore` alone, so the
 * reader's next scroll tries again.
 */
async function loadOlderThreadMessages(
  chatId: string,
  threadId: string,
  recent: number
): Promise<void> {
  const key = messageKeys.thread(chatId, threadId, recent);
  const patch = (update: (read: ThreadMessagesResult) => ThreadMessagesResult) =>
    // No entry (evicted while the page was in flight): nothing to add to.
    queryClient.setQueryData<ThreadMessagesResult>(key, (read) => read && update(read));

  const held = queryClient.getQueryData<ThreadMessagesResult>(key);
  if (!held?.hasMore || held.loadingOlder || held.oldestSeq <= 0) return;
  const beforeSeq = held.oldestSeq;

  patch((read) => ({ ...read, loadingOlder: true }));
  try {
    const page = await chatActions.listMessages(chatId, {
      threadId,
      beforeSeq,
      recent: OLDER_MESSAGES_PAGE_SIZE,
    });
    recordToolResults(chatId, page.messages);
    // A page that cannot move the cursor ends paging whatever hasMore says, so
    // no answer can make this loop.
    const movesCursor = page.oldestSeq > 0 && page.oldestSeq < beforeSeq;
    patch((read) => ({
      // The copies already held win: they may be newer than the page's.
      messages: upsertMessagesById(page.messages, read.messages),
      hasMore: page.hasMore && movesCursor,
      oldestSeq: movesCursor ? page.oldestSeq : beforeSeq,
    }));
  } catch (error) {
    logger.error("[message-queries] Failed to load a thread's older messages:", error);
    reportError(error, { component: "chat", operation: "load_older_thread_messages", chat_id: chatId });
    patch((read) => ({ ...read, loadingOlder: false }));
  }
}

/** Drop a chat's message-list cache entry (used on global reset). */
export function clearMessagesCache(chatId: string): void {
  queryClient.removeQueries({ queryKey: messageKeys.list(chatId) });
}

/** Drop ALL message-list cache entries (used on global reset / logout). */
export function clearAllMessagesCache(): void {
  queryClient.removeQueries({ queryKey: messageKeys.all });
}

// ── Query hooks ─────────────────────────────────────────────────────────────

/**
 * The cold-start seed read for a chat's messages.
 *
 * It races the stream: opening a cold chat issues this read AND subscribes,
 * and the subscription's snapshot can land first. The snapshot is what the
 * stream's cursor describes — every later increment is applied on top of it —
 * so it must not be overwritten by a read that may have been taken before it:
 * a message persisted between the two reads would be in the snapshot, missing
 * from this answer, and never re-sent. Whatever real messages the cache holds
 * by the time this resolves therefore win. Optimistic sends made while it was
 * in flight are kept on top of the answer.
 */
async function seedChatMessages(
  client: QueryClient,
  chatId: string,
  recent: number
): Promise<MessageListResult> {
  // Always bounded. useChatMessages calls this with no options, so an
  // unbounded default would make any cold key (first open of a chat the stream
  // snapshot hasn't seeded) fetch the ENTIRE history — the exact payload the
  // bounded snapshot was introduced to avoid. Older messages are reachable via
  // chatStore.loadOlderMessages.
  const fetched = await chatActions.listMessages(chatId, { recent });
  // The tool calls in this page find their results through the store's
  // index, by tool_call_id; whichever copy of the window wins below, the
  // results it renders must be in it.
  recordToolResults(chatId, fetched.messages);
  const current = client.getQueryData<MessageListResult>(
    messageKeys.list(chatId)
  );
  if (!current) return fetched;
  if (current.messages.some((m) => !isLocalOnlyMessageId(m.id))) {
    return current;
  }
  return current.messages.length === 0
    ? fetched
    : { ...fetched, messages: [...fetched.messages, ...current.messages] };
}

/**
 * Start a cold chat's seed read before it is opened (a press on its row), so
 * the transcript is closer to ready by the time the screen mounts. A no-op for
 * a chat whose messages are already cached — the stream keeps those live.
 */
export function prefetchChatMessages(chatId: string): void {
  if (hasMessagesCache(chatId)) return;
  void queryClient.prefetchQuery({
    queryKey: messageKeys.list(chatId),
    queryFn: ({ client }) =>
      seedChatMessages(client, chatId, DEFAULT_RECENT_MESSAGES),
    ...messageListQueryOptions,
  });
}

/**
 * Reactive read of a chat's message envelope. The SINGLE useQuery definition
 * for messageKeys.list — chatStoreHooks.useChatMessages wraps this with a
 * select-to-array. The queryFn is only a cold-start seed; the chat stream is
 * the live update channel (see messageListQueryOptions above).
 */
export function useMessages(
  chatId?: string,
  options?: { recent?: number }
) {
  return useQuery({
    queryKey: messageKeys.list(chatId!),
    queryFn: ({ client }) =>
      seedChatMessages(
        client,
        chatId!,
        options?.recent ?? DEFAULT_RECENT_MESSAGES
      ),
    enabled: !!chatId,
    ...messageListQueryOptions,
  });
}

const selectSeveralHumanAuthors = (data: MessageListResult): boolean => hasSeveralHumanAuthors(data.messages);

/**
 * Whether more than one person wrote in a chat's loaded messages
 * (lib/messageAuthors). The same entry useMessages reads, narrowed to a
 * boolean, so a row asking re-renders only when the answer changes.
 */
export function useHasSeveralHumanAuthors(chatId?: string): boolean {
  // An observer of the entry useMessages fills, never a fetch of its own
  // (enabled: false still reads and follows the cache). On the app's one
  // client, named: a transcript row renders outside any provider in places,
  // and in its tests.
  return (
    useQuery(
      {
        queryKey: messageKeys.list(chatId ?? ""),
        queryFn: ({ client }) => seedChatMessages(client, chatId!, DEFAULT_RECENT_MESSAGES),
        ...messageListQueryOptions,
        enabled: false,
        select: selectSeveralHumanAuthors,
      },
      queryClient,
    ).data ?? false
  );
}

/**
 * Reactive read of ONE thread's messages.
 *
 * This is a real fetch of that thread, not a filter over the chat-wide list.
 * The distinction is the point: filtering only worked when the thread's
 * messages happened to be inside a window sized for the MAIN transcript, and
 * when they weren't, a spawn preview showed "Starting…" over a thread with
 * hundreds of messages — a wrong answer that looked like a legitimate empty
 * state. A dedicated query cannot express that: it is pending, or it has the
 * thread.
 *
 * It is also the ONLY way a spawn thread's messages reach the client: the
 * chat-open snapshot leaves them out (a spawn renders as one card, and the
 * card is what loads them, when it is opened). So the read is lazy by
 * construction — it runs when a component that renders the thread mounts.
 *
 * The read is always bounded to the thread's newest `recent` messages: the
 * thread view's page by default, fewer for the spawn preview, cached
 * separately. A sub-agent's thread can be far longer than its chat's own
 * transcript, and reading one whole outlasted the RPC's 10s deadline (prod,
 * 2026-12-30: 6,184 messages, 13MB, covered for 21s). `loadOlder` reads the
 * page above, while `hasOlder`.
 *
 * Live updates arrive via fanOutMessagesToThreadCaches from the chat stream,
 * so an ongoing thread stays current without polling — including messages
 * that stream in while the read is in flight.
 *
 * `loadFailed` is a thread with nothing to show because its read failed: show
 * that and offer `retry`, never an empty thread. It stays true while a retry
 * runs (`isRetrying`), until one succeeds.
 */
export function useThreadMessages(
  chatId?: string,
  threadId?: string,
  options?: { recent?: number }
) {
  const recent = options?.recent ?? DEFAULT_RECENT_MESSAGES;
  const query = useQuery({
    queryKey: messageKeys.thread(chatId!, threadId!, recent),
    queryFn: () => fetchThreadMessages(chatId!, threadId!, recent),
    enabled: !!chatId && !!threadId,
    ...messageListQueryOptions,
  });
  const { data, isPending, isFetching, errorUpdateCount, refetch } = query;
  // Not isError: a refetch with no data goes back to "pending".
  const loadFailed = data === undefined && errorUpdateCount > 0;
  const loadOlder = useCallback(() => {
    if (chatId && threadId) void loadOlderThreadMessages(chatId, threadId, recent);
  }, [chatId, threadId, recent]);

  return {
    data: data?.messages,
    hasOlder: data?.hasMore ?? false,
    isLoadingOlder: data?.loadingOlder ?? false,
    loadOlder,
    isPending,
    loadFailed,
    isRetrying: loadFailed && isFetching,
    retry: () => void refetch(),
  };
}

/**
 * Whether a side thread's history (the page the thread view opens on) has not
 * answered yet. This is the per-thread half of "the
 * timeline in view is caught up": a side thread has no stream subscription
 * or snapshot of its own — the chat's subscription carries its live
 * messages, fanned out to this cache — so once the chat has caught up, the
 * thread is current exactly when this read has landed (with anything that
 * streamed during it merged in). A thread already cached is never pending;
 * live updates only upsert into the cache, so they cannot make it pending
 * again. A failed read is not pending either, nor is a retry of it: the thread
 * view says that it failed (`loadFailed`).
 */
export function useIsThreadHistoryPending(
  chatId?: string,
  threadId?: string
): boolean {
  const { isPending, loadFailed } = useThreadMessages(chatId, threadId);
  return !!chatId && !!threadId && isPending && !loadFailed;
}

// ── Mutation hooks ──────────────────────────────────────────────────────────

export function useBranchChat() {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: ({
      chatId,
      messageId,
      title,
      worktreeId,
    }: {
      chatId: string;
      messageId: string;
      title?: string;
      worktreeId?: string;
    }) => chatActions.branchChat(chatId, { messageId, title, worktreeId }),
    onSuccess: ({ chat }) => {
      // The branch response carries the selection the server copied from the
      // source chat; seeding it lets the branch's composer open on the same
      // model without a fetch.
      seedChatDetail(chat);
      queryClient.invalidateQueries({ queryKey: chatKeys.lists() });
    },
  });
}

export function useMarkUnread() {
  return useMutation({
    mutationFn: (chatId: string) => chatActions.markChatUnread(chatId),
  });
}