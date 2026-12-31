/**
 * Pure reducers for the chat stream (processChatStreamUpdates).
 *
 * Everything here is a pure function over (existing state, updates) — no
 * store access, no cache writes, no side effects. chatStore composes these
 * inside its stream orchestrator; behavior is pinned by
 * chatStore.streamEvents.test.ts / chatStore.messageMerge.test.ts.
 */
import {
  ContentBlockType,
  MessageRole,
  StreamingState,
} from "#gen/reliant/v1/chat_pb.js";
import type { ActiveThreadUpdate, ErrorUpdate } from "./events.js";
import { noopLogger, type Logger } from "./logger.js";
import {
  FAILED_SEND_PREFIX,
  idOfMemberSend,
  MEMBER_SEND_PREFIX,
  OPTIMISTIC_USER_PREFIX,
  rowIdOfUndelivered,
  UNDELIVERED_PREFIX,
} from "./send-ids.js";
import type { ContentBlock, Message, ToolCallState, ToolExecutionStateUpdate } from "./types.js";

// Resolve the streaming message a new batch of deltas should build on for a
// given thread. If the existing message is already finalized (COMPLETE — e.g.
// a cancelled stream), it is dropped so new deltas start a fresh message
// instead of appending to stale content. Both delta-processing call sites (the
// synchronous path and the buffered-flush path) share this rule; keeping it in
// one place ensures they can't drift.
export function resolveStreamingBase(
  streamingForChat: Record<string, Message | null> | undefined,
  threadKey: string,
  log: Logger = noopLogger,
): Message | null {
  const current = streamingForChat?.[threadKey] || null;
  if (current?.streamingState === StreamingState.COMPLETE) {
    log.debug("[Streaming] Discarding finalized streaming message before new deltas", {
      thread: threadKey.slice(0, 8),
      oldMsgId: current.id,
    });
    return null;
  }
  return current;
}

/**
 * Generic reducer for the stream-only event logs (errors / info / run outputs /
 * node executions). They all share one shape: snapshot replaces the whole list,
 * incremental upserts by a per-type dedup key, then optionally sort. The four
 * only differ by:
 *   - key:   how to identify "the same entry" for dedup
 *   - merge: how to fold an incoming entry onto an existing one (default: replace)
 *   - sort:  optional comparator applied after folding
 */
export function applyLogSlice<T>(
  existing: T[],
  updates: T[],
  isSnapshot: boolean,
  opts: {
    key: (item: T) => string;
    merge?: (prev: T, next: T) => T;
    sort?: (a: T, b: T) => number;
  },
): T[] {
  // Nothing to fold: hand back the SAME array. Every stream batch runs every
  // slice through here, and most batches (a streaming delta, a tool status)
  // carry none of this slice's entries. A fresh array per batch changed the
  // slice's identity on every network message, which re-rendered every
  // subscriber (ChatContainer → ChatPresenter → the whole timeline, which
  // re-sorts the transcript) for a list that did not change.
  if (updates.length === 0 && (!isSnapshot || existing.length === 0)) {
    return existing;
  }
  const next = isSnapshot ? [] : [...existing];
  for (const update of updates) {
    const k = opts.key(update);
    // A falsy key is not identifiable — never dedup it (always append), matching
    // the original per-reducer guards (e.g. run outputs with no unique_activity_id).
    const idx = k ? next.findIndex((e) => opts.key(e) === k) : -1;
    if (idx >= 0) {
      next[idx] = opts.merge ? opts.merge(next[idx], update) : update;
    } else {
      next.push(update);
    }
  }
  if (opts.sort) next.sort(opts.sort);
  return next;
}

export const bySequenceNumber = (
  a: { sequence_number?: number },
  b: { sequence_number?: number },
) => (a.sequence_number || 0) - (b.sequence_number || 0);

/**
 * Folds a scroll-back page's errors (ListMessagesResponse.errors) into the
 * chat's errors, by id like live ones, but never backward. A page carries each
 * error's newest attempt INSIDE the stretch of history it loads, so an error
 * whose retries run past the page's upper edge arrives as an older attempt
 * than the one the snapshot or the stream already delivered: replacing that
 * would show a finished error as retrying again. An existing entry is replaced
 * only by a strictly newer sequence number; one with no sequence number came
 * from the stream, which is newer than any history, and is kept.
 */
export function applyHistoricalErrors(
  existing: ErrorUpdate[],
  page: ErrorUpdate[],
): ErrorUpdate[] {
  return applyLogSlice(existing, page, false, {
    key: (e) => e.id,
    merge: (prev, next) =>
      prev.sequence_number && (next.sequence_number || 0) > prev.sequence_number ? next : prev,
  });
}

// Tool-call statuses that must not be clobbered by a late "completed": once a
// user cancels a tool, a completion racing in right after must not resurrect
// it.
//
// "backgrounded" is deliberately NOT here. It is a promise of a later outcome,
// not an outcome: when the process exits, the server closes the call and
// streams its real status (completed / failed / cancelled), and that update
// must land. Listing it here threw the completion away, so an open chat kept
// showing a running process for a command that had already finished.
export const TERMINAL_TOOL_STATUSES = new Set(["cancelled"]);

// Statuses that mean "this tool's work is no longer in the foreground", so a
// stream ending underneath it says nothing about it. "backgrounded" belongs
// here: the user asked the process to outlive the turn that started it.
const DETACHED_TOOL_STATUSES = new Set(["backgrounded"]);

// Statuses a tool reached by actually running to an outcome. A late "cancelled"
// must not overwrite one: cancelling a single tool used to take its siblings
// down with it, and a completed tool repainted as cancelled is a lie about work
// the user already has the results of. Whichever terminal status lands first is
// the one that describes what the tool did.
export const SETTLED_TOOL_STATUSES = new Set(["completed", "failed"]);

/**
 * Fold tool-execution-state updates into the per-call status Map (keyed by
 * tool_call_id). Maps "denied" → "failed", and guards terminal statuses. Pure:
 * returns a new Map, leaving the input untouched — or the input itself when
 * there is nothing to fold, so a batch with no tool updates keeps the Map's
 * identity (every rendered message and tool card subscribes to it). Not
 * snapshot-aware — tool call state is always merged incrementally.
 */
export function applyToolCallStateUpdates<S extends ToolCallState = ToolCallState>(
  existing: Map<string, S>,
  updates: ToolExecutionStateUpdate[],
  chatId: string,
): Map<string, S> {
  if (updates.length === 0) return existing;
  const next = new Map(existing);
  for (const update of updates) {
    const prev = next.get(update.tool_call_id);
    const mappedStatus: S["status"] =
      update.status === "denied" ? "failed" : update.status;

    if (
      prev &&
      TERMINAL_TOOL_STATUSES.has(prev.status) &&
      !prev.inferred &&
      mappedStatus === "completed"
    ) {
      continue; // don't overwrite a terminal state with a stale completion
    }

    // An INFERRED cancel is the client's deduction, not a reported fact: the
    // abort pass cancels every tool that had not yet reported an outcome when
    // its stream ended. A tool already past the point of no return finishes
    // anyway, and its real outcome arrives here afterwards — so the deduction
    // must yield to it, or the card reads "cancelled" beside the result the
    // tool actually produced, with nothing left to correct it (this Map has no
    // TTL and is never reconciled against the durable rows).
    //
    // Only a real outcome may override it. Another inferred cancel, or a
    // non-terminal status arriving late, changes nothing.
    if (
      prev?.inferred &&
      TERMINAL_TOOL_STATUSES.has(prev.status) &&
      !SETTLED_TOOL_STATUSES.has(mappedStatus)
    ) {
      continue;
    }

    if (
      prev &&
      SETTLED_TOOL_STATUSES.has(prev.status) &&
      mappedStatus === "cancelled"
    ) {
      continue; // a tool that ran to an outcome was not cancelled
    }

    // A backgrounded tool moves only to a REPORTED outcome. A late
    // "executing"/"pending" is stale (the call already left the foreground),
    // and an inferred cancel is the abort pass guessing about a stream the
    // process deliberately outlives — neither describes what the process did.
    if (
      prev &&
      DETACHED_TOOL_STATUSES.has(prev.status) &&
      (update.inferred === true ||
        !(SETTLED_TOOL_STATUSES.has(mappedStatus) || mappedStatus === "cancelled"))
    ) {
      continue;
    }

    next.set(update.tool_call_id, {
      ...prev,
      id: update.tool_call_id,
      sessionId: chatId,
      toolName: update.tool_name,
      status: mappedStatus,
      timestamp: update.timestamp,
      // Carried explicitly rather than spread from `prev`: a status that was
      // once inferred and is now reported must stop being provisional.
      inferred: update.inferred === true,
      // Which child a spawn started is fixed once known. Not every emitter of
      // a status knows it (a call_llm cancellation, the abort pass), so a
      // later update that omits it must not erase it — the card would lose
      // its thread and fall back to "Starting…".
      childWorkflowId: update.child_workflow_id || prev?.childWorkflowId,
    } as S);
  }
  return next;
}

// Finalize reasons that mean the stream STOPPED rather than finished. A step
// cancelled mid-stream persists nothing and is re-dispatched (all-or-nothing),
// so the assistant message id named by the marker never becomes a row — the
// blocks streamed under it are all the record there will ever be of it.
const ABORTED_FINALIZE_REASONS = new Set(["cancelled", "aborted"]);

export function isAbortedFinalizeReason(reason: string | undefined): boolean {
  return !!reason && ABORTED_FINALIZE_REASONS.has(reason);
}

/**
 * Whether a tool that already carries this status describes its own outcome
 * well enough that a stream ending underneath it must leave it alone.
 *
 * "completed"/"failed" ran to a result the user already has. "backgrounded" is
 * a deliberate request to keep the tool running past the turn that started it,
 * so the stream stopping says nothing about it. "cancelled" is already settled.
 */
export function toolStatusSurvivesStreamAbort(
  status: string | undefined,
): boolean {
  if (!status) return false;
  return (
    SETTLED_TOOL_STATUSES.has(status) ||
    TERMINAL_TOOL_STATUSES.has(status) ||
    DETACHED_TOOL_STATUSES.has(status)
  );
}

/**
 * Settle the tool blocks of a streaming placeholder whose stream was cancelled
 * or aborted, returning the tool-call ids that had not reached an outcome.
 *
 * A tool block only counts as unsettled when nothing else already described
 * what it did: `settledStatuses` carries the durable/live statuses that landed
 * on the separate tool-state channel, and a tool that genuinely completed keeps
 * that status. Everything left really did stop when the stream stopped, so it
 * settles to "cancelled" rather than being left mid-flight.
 *
 * Pure: returns a new message with new blocks, leaving the input untouched.
 */
export function settleCancelledStreamBlocks(
  message: Message,
  settledStatuses: Map<string, ToolCallState> | undefined,
): { message: Message; cancelledToolCallIds: string[] } {
  const cancelledToolCallIds: string[] = [];
  const blocks = (message.contentBlocks || []) as Array<
    Message["contentBlocks"][number] & { status?: string }
  >;

  const nextBlocks = blocks.map((block) => {
    if (!block || block.type !== ContentBlockType.TOOL_CALL) return block;
    if (block.status) return block;
    const durable = block.toolCallId
      ? settledStatuses?.get(block.toolCallId)?.status
      : undefined;
    if (toolStatusSurvivesStreamAbort(durable)) return block;
    if (block.toolCallId) cancelledToolCallIds.push(block.toolCallId);
    return { ...block, status: "cancelled" };
  });

  return {
    message: {
      ...message,
      contentBlocks: nextBlocks,
      streamingState: StreamingState.COMPLETE,
    },
    cancelledToolCallIds,
  };
}

const COMPACT_THREAD_ID_SUFFIX = "-compact";

function threadMergeKey(update: ActiveThreadUpdate): string {
  return update.thread || update.id;
}

function threadDisplayEntry(prev: ActiveThreadUpdate, next: ActiveThreadUpdate): ActiveThreadUpdate {
  if (prev.id.endsWith(COMPACT_THREAD_ID_SUFFIX) && !next.id.endsWith(COMPACT_THREAD_ID_SUFFIX)) {
    return next;
  }
  return prev;
}

// Shallow field-by-field comparison of a merged entry against the entry
// already in the list. Every field mergeActiveThreads can produce is scalar
// or a small plain object (router_decision), so Object.is per top-level field
// (with one level deeper for router_decision) is exact — no false "unchanged".
function threadEntryUnchanged(
  prev: ActiveThreadUpdate,
  merged: ActiveThreadUpdate,
): boolean {
  if (
    prev.id !== merged.id ||
    prev.thread !== merged.thread ||
    prev.chat_id !== merged.chat_id ||
    prev.workflow_id !== merged.workflow_id ||
    prev.workflow_name !== merged.workflow_name ||
    prev.run_id !== merged.run_id ||
    prev.agent_name !== merged.agent_name ||
    prev.title !== merged.title ||
    prev.is_planning_mode !== merged.is_planning_mode ||
    prev.status !== merged.status ||
    prev.current_activity !== merged.current_activity ||
    prev.current_activity_started_at !== merged.current_activity_started_at ||
    prev.spawned_by_tool_call_id !== merged.spawned_by_tool_call_id ||
    prev.spawned_by_node_id !== merged.spawned_by_node_id ||
    prev.origin !== merged.origin ||
    prev.origin_node_id !== merged.origin_node_id ||
    prev.thread_title !== merged.thread_title ||
    prev.created_at !== merged.created_at ||
    prev.completed_at !== merged.completed_at
  ) {
    return false;
  }
  const prevRd = prev.router_decision;
  const mergedRd = merged.router_decision;
  if (prevRd === mergedRd) return true;
  if (!prevRd || !mergedRd) return false;
  return prevRd.workflow === mergedRd.workflow && prevRd.preset === mergedRd.preset;
}

/**
 * Merge active-thread updates into the existing thread list (dedup by logical
 * thread, not just event id).
 * When a later update (e.g. a completion) omits identity fields, the prior
 * values are preserved so the timeline keeps thread names and routing info.
 * Pure — the caller writes the result to threadActivityStore.
 *
 * Identity-stable: a merge that produces no observable change returns the
 * SAME array reference (and untouched entries keep their own object
 * reference), so a downstream memo keyed on this array does not invalidate
 * for a repeated no-op update (e.g. a duplicate status ping). When in doubt
 * this always falls through to producing a new reference — a missed update
 * would be worse than an extra render.
 */
export function mergeActiveThreads(
  existing: ActiveThreadUpdate[],
  updates: ActiveThreadUpdate[],
): ActiveThreadUpdate[] {
  const next = [...existing];
  let changed = false;
  for (const update of updates) {
    const updateKey = threadMergeKey(update);
    const idx = next.findIndex((t) => threadMergeKey(t) === updateKey);
    if (idx >= 0) {
      const prev = next[idx];
      const displayEntry = threadDisplayEntry(prev, update);
      const merged: ActiveThreadUpdate = {
        ...prev,
        ...update,
        id: displayEntry.id,
        thread_title: update.thread_title || prev.thread_title,
        spawned_by_node_id: update.spawned_by_node_id || prev.spawned_by_node_id,
        origin: update.origin || prev.origin,
        origin_node_id: update.origin_node_id || prev.origin_node_id,
        workflow_id: update.workflow_id || prev.workflow_id,
        spawned_by_tool_call_id:
          update.spawned_by_tool_call_id || prev.spawned_by_tool_call_id,
        router_decision: update.router_decision || prev.router_decision,
        created_at: displayEntry.created_at,
      };
      if (threadEntryUnchanged(prev, merged)) {
        // Keep prev's reference — nothing observable changed for this entry.
        continue;
      }
      next[idx] = merged;
      changed = true;
    } else {
      next.push(update);
      changed = true;
    }
  }
  return changed ? next : existing;
}

/**
 * Whether a snapshot should REPLACE the cached message list outright, or be
 * merged onto it.
 *
 * Replace is the default: it is the guard against a snapshot for a DIFFERENT
 * (or stale) chat contaminating this list. But the initial snapshot is BOUNDED
 * to the newest N messages, so a mid-session reconnect re-delivers that same
 * bounded window — and replacing then would silently discard every older page
 * the user had scrolled back and loaded, yanking them to the bottom of the chat
 * mid-read.
 *
 * What distinguishes the two cases is overlap: a reconnect snapshot for this
 * chat shares message ids with what we hold, a foreign/stale one shares none.
 * So we preserve history only when both hold:
 *   1. the snapshot overlaps the cached list by at least one id (proves it is
 *      continuous with the history we already have), and
 *   2. the cache holds MORE messages than the snapshot (proves there is loaded
 *      history the snapshot would destroy).
 * Otherwise nothing would be lost by replacing, so we replace.
 *
 * Deliberately keyed on overlap rather than on "the snapshot's newest message
 * is already present": messages that arrive while the stream is down make the
 * newest snapshot message genuinely new, and that is exactly a reconnect — the
 * case this is meant to survive. Those new messages are upserted by the merge.
 *
 * Exported because the snapshot's replace/merge decision is not local to the
 * message list: chatStore rebuilds the per-chat tool-result index from scratch
 * on a replacing snapshot, and that index must be MERGED whenever the messages
 * were, or preserved older assistant messages render tool calls with no results.
 */
export function snapshotReplacesMessages(
  existing: Message[],
  incoming: Message[],
): boolean {
  const existingIds = new Set(existing.map((m) => m.id));
  const overlaps = incoming.some((m) => existingIds.has(m.id));
  const wouldLoseHistory = existing.length > incoming.length;
  return !overlaps || !wouldLoseHistory;
}

/**
 * Merge a batch of persisted messages into a chat's message list.
 * - Snapshot: replace the whole list (prevents cross-chat/stale contamination),
 *   unless it is a reconnect re-delivery of history we already hold — see
 *   snapshotReplacesMessages.
 * - Incremental: upsert by id onto `existing`, and drop the optimistic user
 *   placeholder (`optimistic-user-*`) once a real user message arrives.
 * A failed send (`optimistic-failed-*`, see lib/pendingSends.ts) survives both:
 * the server never got it, so nothing it sends describes it. So does a member's
 * undelivered message (`optimistic-undelivered-*`), which only the member's read
 * of their own mailbox describes, until it is sent again under the same id and
 * so named as a pending send is, below.
 * A member's pending send (`optimistic-member-*`, see send-ids.ts) survives
 * both too, until something names it: the saved message under its id, or
 * `drained` (the queued-row ids of this batch's agent_messages_drained
 * updates) listing it. Nothing else does, a snapshot included: it carries no
 * drain announcement, and a message with the same author and words is no proof
 * (short ones repeat, and nothing in a message says it was saved after this
 * send). A drain the client missed leaves the bubble beside the saved message
 * rather than risk a pending message vanishing.
 * Both keep the bodies the client holds: an incoming message whose blocks the
 * server sent elided (a toolBodies: "stub" read) keeps the full body of each
 * such block it already has — see keepHeldBodies.
 * Pure — `existing` comes from the RQ message cache; the result is written back
 * to it. Ordering is applied later by sortMessagesForDisplay at the render layer.
 */
export function mergeMessages(
  existing: Message[],
  incoming: Message[],
  isSnapshot: boolean,
  drained: ReadonlySet<string> = NONE_DRAINED,
): Message[] {
  const incomingIds = new Set(incoming.map((m) => m.id));
  const memberSendDone = (m: Message): boolean => {
    const id = idOfMemberSend(m.id) ?? rowIdOfUndelivered(m.id);
    return id !== null && (incomingIds.has(id) || drained.has(id));
  };

  if (isSnapshot && snapshotReplacesMessages(existing, incoming)) {
    // Replacing the list must not take away the user's only copy of a message
    // that was never sent, nor its Retry; nor a member's message the run has
    // queued, which no snapshot describes.
    const failed = existing.filter((m) => m.id.startsWith(FAILED_SEND_PREFIX));
    const pending = existing.filter(
      (m) => (m.id.startsWith(MEMBER_SEND_PREFIX) || m.id.startsWith(UNDELIVERED_PREFIX)) && !memberSendDone(m),
    );
    let replacement = incoming;
    if (incoming.some(hasElidedBlock)) {
      const held = new Map(existing.map((m) => [m.id, m]));
      replacement = incoming.map((m) => {
        const prior = held.get(m.id);
        return prior ? keepHeldBodies(prior, m) : m;
      });
    }
    return [...replacement, ...pending, ...failed];
  }

  let next = existing.filter((m) => !memberSendDone(m));

  const hasRealUserMessage = incoming.some(
    (m) =>
      m.role === MessageRole.USER && !m.sender && !m.id.startsWith(OPTIMISTIC_USER_PREFIX),
  );
  if (hasRealUserMessage) {
    next = next.filter((m) => !m.id.startsWith(OPTIMISTIC_USER_PREFIX));
  }

  for (const newMessage of incoming) {
    const idx = next.findIndex((m) => m.id === newMessage.id);
    if (idx >= 0) next[idx] = keepHeldBodies(next[idx]!, newMessage);
    else next.push(newMessage);
  }
  return next;
}

const NONE_DRAINED: ReadonlySet<string> = new Set();

/** Whether the server left any of a message's block bodies out (ContentBlock.body_elided). */
export function hasElidedBlock(message: Message): boolean {
  return (message.contentBlocks || []).some((block) => block.bodyElided);
}

/**
 * `incoming` with the bodies `held` has and it lacks. A block the server sent
 * elided (body_elided: a skeleton input, a stub result, empty thinking) that
 * `held` holds in full under the same block id takes the held body: its
 * input, content, truncated and original_size. Every other field comes from
 * `incoming`, the newer copy. A block's body never changes once it is
 * written, so the held body is the block's body — but only once it is
 * written: a held copy that was still streaming (a disconnect while the LLM
 * wrote a tool's arguments) holds a PARTIAL body under the same block id.
 * So bodies are kept only from a held message that is COMPLETE; any other
 * held copy leaves the incoming elision marker in place, and the row fetches
 * the finished body when it is shown.
 *
 * This is the live → reload → resync path: a turn watched live holds full
 * blocks, a reconnect's snapshot re-delivers them as stubs, and the rows the
 * user has open must not blank out. Returns `incoming` itself when nothing is
 * restored, so a FULL read costs one scan of its blocks.
 */
export function keepHeldBodies(held: Message, incoming: Message): Message {
  if (held === incoming || !hasElidedBlock(incoming)) return incoming;
  if (held.streamingState !== StreamingState.COMPLETE) return incoming;
  const heldBlocks = new Map<string, ContentBlock>();
  for (const block of held.contentBlocks || []) {
    if (block.id && !block.bodyElided) heldBlocks.set(block.id, block);
  }
  let restored = false;
  const contentBlocks = incoming.contentBlocks.map((block) => {
    const body = block.bodyElided && block.id ? heldBlocks.get(block.id) : undefined;
    if (!body) return block;
    restored = true;
    const { bodyElided: _elided, bodySize: _size, ...rest } = block;
    return {
      ...rest,
      input: body.input,
      content: body.content,
      truncated: body.truncated,
      originalSize: body.originalSize,
    } as ContentBlock;
  });
  return restored ? { ...incoming, contentBlocks } : incoming;
}

// ── Shared predicates of the streaming-message protocol ─────────────────────

/** Main thread: undefined, "0", or the chat id itself; any other value is a spawned thread's id. */
export function normalizeThreadKey(chatId: string, thread: string | undefined): string {
  if (!thread || thread === "0" || thread === chatId) return chatId;
  return thread;
}

/** Whether content blocks indicate a streaming (incomplete) message. */
export function isMessageBlocksStreaming(contentBlocks: ContentBlock[] | undefined): boolean {
  if (!contentBlocks || contentBlocks.length === 0) return false;
  return contentBlocks.some((block) => {
    if (block.type === ContentBlockType.TEXT) {
      return block.content === undefined || block.content === "";
    }
    if (block.type === ContentBlockType.TOOL_CALL) return block.input === undefined;
    if (block.type === ContentBlockType.TOOL_RESULT) return block.content === undefined;
    return false;
  });
}

/** Whether a message has all its blocks. */
export function isMessageComplete(msg: Message): boolean {
  const blocks = msg.contentBlocks;
  if (!blocks || blocks.length === 0) return false;
  return !isMessageBlocksStreaming(blocks);
}

/**
 * The smallest positive seq in a message list, 0 when none has one: the paging
 * cursor for "everything older than this". A message without a seq carries no
 * position, and counting it would make the cursor 0, which ends scroll-back.
 */
export function oldestSeqOf(messages: readonly Message[]): number {
  let oldest = 0;
  for (const message of messages) {
    const seq = Number(message.seq ?? 0);
    if (seq <= 0) continue;
    if (oldest === 0 || seq < oldest) oldest = seq;
  }
  return oldest;
}
