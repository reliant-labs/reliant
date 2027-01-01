/**
/**
 * InterleavedTimeline - Single chronological timeline with workflow context
 *
 * Shows all messages in chronological order with workflow context via colored
 * borders. Fork/handoff points shown as dividers.
 *
 * Key design:
 * - WorkflowExecution is source of truth for structure (forks, names, status)
 * - Messages provide content and timeline order (sorted by timestamp)
 * - workflow_id on messages links to WorkflowExecution (must exist - no fallbacks)
 * - Handoffs detected from workflow_id changes in message stream
 */

import React, { useMemo, useCallback, useRef, useState, useEffect, memo } from "react";
import { ContentBlockType, MessageRole, DisplayStyle, StreamingState } from "../../../gen/reliant/v1/chat_pb";
import { acknowledgeScrollToMessage } from "../../../lib/scrollToMessage";
import { END_THRESHOLD_PX, useTimelineVirtualizer, distanceFromStart } from "./useTimelineVirtualizer";
import { FLOATING_BAR_SURFACE, useFloatingChrome, useFloatingChromeInsets } from "../floatingChrome";
import { useSurface } from "../../../lib/surfaceContext";
import { transcriptDateLabels } from "./transcriptPresentation";
import { Mic, GitBranch, ArrowRightLeft, Plus, ArrowUp, Route, Loader2 } from "lucide-react";
import { callStarts } from "../../Voice/callTimeline";
import { isToolUse } from "../../Voice/liveTranscript";
import { ToolUseLine } from "../../Voice/SpokenMarker";
import { CallLine, isSpoken, lineAges } from "../../Voice/CallLine";
import Tooltip from "../../forge-ui/tooltip";
import { createPortal } from "react-dom";
import { ChatMessage } from "../ChatMessage";
import { CompactionMessage, isCompactionMessage } from "../CompactionMessage";
import { AgentMessageCard, isAgentMessage } from "../AgentMessageCard";
import { WorkflowErrorMessage } from "../WorkflowErrorMessage";
import { WorkflowInfoMessage } from "../WorkflowInfoMessage";
import { SystemNotificationMessage } from "../SystemNotificationMessage";
import { RunStepExecution } from "../RunStepExecution";
import type { Message } from "../../../api/client";
import type { Approval } from "../../../gen/reliant/v1/approval_pb";
import type {
  ErrorUpdate,
  InfoUpdate,
  RunOutputUpdate,
} from "../../../types/streaming";
import type { WorkflowExecution, ThreadOrigin } from "../ExecutionSidebar/types";
import { cn } from "../../../lib/utils";
import { sortMessagesForDisplay } from "../../../lib/messageOrder";
import { cleanTemporalErrorMessage } from "../../../lib/temporalErrors";
import { getThreadColor, formatNodeId, resolveThreadNameFromActiveThreads, resolveRouterDecisionFromActiveThreads, isSpawnOrigin } from "./threadUtils";
import { useActiveThreads } from "../../../store/threadActivityStore";
import { useToolResultsByCallId } from "../../../store/chatStoreHooks";
import { logger } from "../../../lib/logger";
import { getSpawnDisplayMode } from "../../Settings/SpawnDisplaySettings";
import { messageText } from "../../../lib/transcript";
import { pinnedPromptFirstLine, usePinnedPromptForm } from "./pinnedPromptForm";
import { useChatThreadMode } from "./useChatThreadMode";
import {
  buildSimplifiedTimeline,
  createFoldKeys,
  createSegmentReader,
  type MessageSlice,
  type WorkItem,
} from "./simplifiedTurns";
import { createSurfacedPredicate } from "./surfacedExecutions";
import { isWaitForTool } from "../../../lib/waits";
import { TurnWorkFold } from "../TurnWorkFold";
import { LiveTurnFoldContext } from "./liveTurnContext";
import {
  measureRows,
  resolvePinnedUserMessage,
  TIMELINE_ROW_INDEX_ATTR,
} from "./pinnedHeader";

interface InterleavedTimelineProps {
  messages: Message[];
  approvals?: Approval[];
  errorEvents?: ErrorUpdate[];
  infoEvents?: InfoUpdate[];
  runOutputs?: RunOutputUpdate[];
  chatId: string;
  workflowExecution?: WorkflowExecution;
  /** Selected thread IDs to display. If null/undefined, shows all threads. */
  selectedThreads?: Set<string> | null;
  /** Whether the chat is currently streaming (used to hide branch icon on latest message) */
  isStreaming?: boolean;
  /** A voice call is on in this chat: no row keeps its actions on screen while people talk (hover still shows them). */
  onCall?: boolean;
  /** The page is the call screen (Voice/CallScreen): spoken lines are drawn as CallLine, from the bottom up, and no prompt is pinned. */
  callScreen?: boolean;
  /** Callback when the transcript arrives at, or leaves, the bottom */
  onAtBottomStateChange?: (atBottom: boolean) => void;
  /** Footer element rendered at the bottom of the transcript (e.g. thinking indicator) */
  footer?: React.ReactNode;
  /** Callback to select/navigate to a thread (e.g. from spawn preview "Open Thread" button) */
  onSelectThread?: (threadId: string | null) => void;
  /** Callback exposed so external "scroll to bottom" buttons can resume follow mode */
  onResumeFollow?: (cb: () => void) => void;
  /**
   * Load the next page of older messages (scroll-back paging). Called when the
   * user reaches the top of the list. Omit to disable paging entirely.
   */
  onLoadOlderMessages?: () => void;
  /** Whether an older-message page is currently in flight (renders a spinner). */
  isLoadingOlderMessages?: boolean;
  /** Whether older messages remain to be loaded. Gates the startReached trigger. */
  hasOlderMessages?: boolean;
  /**
   * An element in the chat's top bar to render the pinned prompt into (one
   * quiet line inside the bar), instead of a bar of its own over the
   * transcript. Absent (a host with no top bar): the overlay, as before.
   */
  pinnedPromptSlot?: HTMLElement | null;
}

/** Minimal info needed for rendering - derived from WorkflowExecution */

interface RouterDecision {
  workflow: string;
  preset: string;
}

interface WorkflowDisplay {
  id: string;
  thread: string;
  name: string;
  color: string;
  parentThread?: string;
  isMain: boolean;
  /** How this thread was created — read from threads.origin via the API. */
  origin: ThreadOrigin;
  /** Whether this thread was created by the spawn tool (not a workflow node) */
  isSpawn: boolean;
  /** Routing decision metadata, set when thread was created by a router node */
  routerDecision?: RouterDecision;
}

type TimelineItem =
  /**
   * `slice` is set only in the simplified thread mode, on the prose rows of a
   * message that also did tool work: the message renders just those segments
   * (see simplifiedTurns.ts). `key` names every such row but the message's
   * first, since one message can then yield several rows.
   */
  | { type: "message"; message: Message; workflow: WorkflowDisplay; slice?: MessageSlice; key?: string }
  /** Simplified thread mode only: one folded run of work. */
  | WorkItem<WorkflowDisplay>
  | { type: "thread-start"; workflow: WorkflowDisplay; parentName: string }
  | { type: "handoff"; toName: string; color: string; key: string }
  /**
   * `error` is the representative (earliest) failure and is what renders.
   * `errors` is every failure collapsed into this row — length 1 in the normal
   * case, N when several threads failed the same way at the same time. See
   * groupVisibleErrors.
   */
  | { type: "error"; error: ErrorUpdate; errors: ErrorUpdate[] }
  | { type: "info"; info: InfoUpdate }
  | { type: "run_output"; runOutput: RunOutputUpdate };

/**
 * Row key for a timeline item at a given index into timelineItems.
 *
 * Derived on demand rather than baked into the item, because a `key` field
 * would force a fresh wrapper object per row on every rebuild — and the
 * timeline rebuilds on every streamed delta, so that is thousands of
 * throwaway allocations a second during a long response.
 *
 * A handoff carries no id of its own, so it is keyed on the message that
 * triggered it. Keying on position would rename it whenever an older page is
 * prepended, and the virtualizer re-finds the row the reader is on by key: a
 * renamed anchor row means the prepend is not compensated and the view jumps.
 */
function timelineItemKey(item: TimelineItem): string {
  switch (item.type) {
    case "message":
      return item.key ?? item.message.id;
    case "work":
      return item.work.key;
    case "thread-start":
      return `thread-${item.workflow.thread}`;
    case "handoff":
      return item.key;
    case "error":
      // Keyed on the representative plus the group size: a row that absorbs a
      // late sibling must remount rather than reuse the ungrouped row's key.
      return `error-${item.error.id}-${item.errors.length}`;
    case "info":
      return `info-${item.info.id}`;
    case "run_output":
      return `run-${item.runOutput.id}`;
  }
}

/** When a timeline item happened, for placing timestamped events among them. */
function timelineItemTime(item: TimelineItem): number | null {
  const at =
    item.type === "message" ? item.message.createdAt
      : item.type === "error" ? item.error.timestamp
        : item.type === "info" ? item.info.timestamp
          : item.type === "run_output" ? item.runOutput.timestamp
            : undefined;
  if (!at) return null;
  const ms = new Date(at).getTime();
  return Number.isNaN(ms) ? null : ms;
}

/**
 * Where an event that happened at `time` goes: after the last item at or
 * before it — a message, or an event already placed. Anchoring on messages
 * alone put every event after the same message at that message's index, so
 * the later-inserted one landed first: two errors after one message rendered
 * newest first, and an info always ahead of an error it followed.
 */
function insertionIndex(items: readonly TimelineItem[], time: number): number {
  for (let i = items.length - 1; i >= 0; i--) {
    const at = timelineItemTime(items[i]);
    if (at !== null && at <= time) return i + 1;
  }
  return 0;
}

/**
 * How far apart two identical failures may be and still read as ONE incident.
 *
 * When a provider goes down, every thread that happens to be mid-LLM-call
 * fails independently, and each failure is a genuinely separate row in the
 * database — different activity, different thread, different attempt number.
 * They are not duplicates and must never be merged in the store or the DB.
 * But to the user they are one outage, and N stacked identical banners read
 * as N problems.
 *
 * 60s is chosen from the observed data: a real chat produced three such rows
 * within 15 seconds and another produced five within the same minute, while
 * genuinely distinct incidents in those chats were minutes apart. The window
 * is anchored to the FIRST error in a group rather than sliding off the most
 * recent one, so a long stream of failures cannot chain into one unbounded
 * row that claims a five-minute outage was a single moment.
 */
export const CONCURRENT_ERROR_WINDOW_MS = 60_000;

/**
 * One rendered error row: the representative failure plus every failure
 * collapsed into it. `errors` always contains `error` and is length 1 unless
 * a collapse happened.
 */
export interface ErrorGroup {
  error: ErrorUpdate;
  errors: ErrorUpdate[];
}

/**
 * Whether a thread is currently on screen, given the thread filter.
 *
 * The main thread ships under three encodings — the chat id itself, "0", and
 * the empty string — and an absent thread means main. Extracted from the
 * timeline memo so error scoping and message scoping cannot drift, and so the
 * main-thread-id-equals-chat-id case can be pinned by a test.
 */
export function createThreadVisibilityCheck(
  chatId: string,
  selectedThreads: Set<string> | null | undefined,
): (thread: string | undefined) => boolean {
  const showAll = !selectedThreads || selectedThreads.size === 0;
  return (thread: string | undefined) => {
    // Treat undefined/empty thread as main thread
    const effectiveThread = thread || chatId;
    if (showAll) return true;
    if (selectedThreads?.has(effectiveThread)) return true;
    const isMain =
      effectiveThread === chatId || effectiveThread === "0" || effectiveThread === "";
    const selectedMain =
      selectedThreads?.has(chatId) ||
      selectedThreads?.has("0") ||
      selectedThreads?.has("");
    return isMain && selectedMain;
  };
}

/**
 * The user-visible identity of a failure: what the row will actually say.
 *
 * Grouping on the DISPLAYED text is deliberate — two rows the user cannot tell
 * apart are what makes a stack of banners feel like a bug, and two rows that
 * read differently must stay separate however similar their internals are.
 * Prefers the backend's `error_summary`, falling back to the same cleaned
 * message the row renders when there is none.
 */
function errorDisplayIdentity(error: ErrorUpdate): string {
  return error.error_summary?.trim() || cleanTemporalErrorMessage(error.error_message);
}

/**
 * The thread an error belongs to. One with no thread was raised by chat-level
 * work — title generation, the daemon preflight, the main run's own status
 * writes — and belongs to the MAIN thread, whose id is the chat id. That is
 * the same default a thread-less message gets (`msg.thread || chatId`).
 *
 * It used to mean "visible in every thread". That turned any producer that
 * forgot to stamp a thread into errors leaking across the chat: observed, six
 * EnqueueAgentMessage failures from other spawns rendered at the top of a
 * spawn thread started days after they happened.
 */
function errorThread(error: ErrorUpdate): string {
  return error.thread || error.chat_id;
}

/**
 * Filter errors to the visible threads and collapse concurrent identical
 * failures into single rows.
 *
 * Pure and derived: the input array and its entries are never mutated. Two
 * errors collapse only when ALL of these hold:
 *   - several threads are visible (`collapseAcrossThreads`). When the user has
 *     one thread selected they are looking AT that thread and want its own
 *     error, so nothing collapses.
 *   - same chat. Errors from different chats are never merged.
 *   - same displayed summary (see errorDisplayIdentity).
 *   - within CONCURRENT_ERROR_WINDOW_MS of the group's first error.
 *   - DIFFERENT threads. Two failures on one thread are two things that
 *     happened to that thread; a retry series of one failure is already folded
 *     store-side by id (see applyErrorUpdates).
 *
 * An error with no thread is a main-thread error (see errorThread) for both
 * visibility and grouping.
 */
export function groupVisibleErrors(
  errors: readonly ErrorUpdate[],
  opts: {
    isVisible: (thread: string | undefined) => boolean;
    collapseAcrossThreads: boolean;
  },
): ErrorGroup[] {
  const visible = errors.filter((error) => opts.isVisible(errorThread(error)));

  if (!opts.collapseAcrossThreads) {
    return visible.map((error) => ({ error, errors: [error] }));
  }

  // Ascending by time so a group's first entry is its earliest, which is what
  // anchors the window and what represents the row on the timeline. Sorted on
  // a copy — `errorEvents` belongs to the store.
  const ordered = [...visible].sort(
    (a, b) => new Date(a.timestamp).getTime() - new Date(b.timestamp).getTime(),
  );

  const groups: Array<{
    group: ErrorGroup;
    anchorTime: number;
    identity: string;
    threads: Set<string>;
  }> = [];

  for (const error of ordered) {
    const thread = errorThread(error);
    const identity = errorDisplayIdentity(error);
    const time = new Date(error.timestamp).getTime();
    const open = groups.find(
      (candidate) =>
        candidate.identity === identity &&
        candidate.group.error.chat_id === error.chat_id &&
        !candidate.threads.has(thread) &&
        time - candidate.anchorTime <= CONCURRENT_ERROR_WINDOW_MS,
    );

    if (open) {
      open.group.errors.push(error);
      open.threads.add(thread);
      continue;
    }

    groups.push({
      group: { error, errors: [error] },
      anchorTime: time,
      identity,
      threads: new Set([thread]),
    });
  }

  return groups.map((entry) => entry.group);
}

/**
 * An error row, with the count when several threads failed the same way at the
 * same time. A thin wrapper rather than a prop on WorkflowErrorMessage: the
 * count is a fact about this timeline's grouping, not about the error itself,
 * and the presentational component stays unaware of it.
 */
const GroupedErrorRow = memo(function GroupedErrorRow({
  error,
  errors,
}: ErrorGroup) {
  const affectedThreads = errors.length;
  return (
    <div>
      {affectedThreads > 1 && (
        <div className="pb-1 text-meta text-muted-foreground">
          ×{affectedThreads} — the same failure hit {affectedThreads} threads at once
        </div>
      )}
      <WorkflowErrorMessage error={error} />
    </div>
  );
});

/**
 * The conversation column (§2.2 of the chat design): one width for every
 * transcript row, the pinned prompt and the footer, with the gutter inside
 * it. Fluid up to `--chat-column` of content (the gutter is added to the
 * cap, so a row's content edge is the composer's). The composer and the
 * new-chat screen read the same `--chat-column` and `--chat-gutter`.
 */
const COLUMN_CLASS =
  "mx-auto w-full max-w-[calc(var(--chat-column)+2*var(--chat-gutter))] px-[var(--chat-gutter)]";
/** The column's gutter alone, for a full-width strip whose text aligns with it. */
const GUTTER_CLASS = "px-[var(--chat-gutter)]";

/**
 * How far past the header's bottom edge an already-pinned user message must
 * travel before it gives the header up. Applied to release only — see the
 * reasoning on PinnedHeaderInput.releaseHysteresisPx. Large enough to swallow
 * sub-pixel layout corrections, and small on purpose: the first message's
 * bottom edge has to clear `header + this` for the header to leave at the top
 * of the transcript, and a full line of slack made that unreachable.
 */
const PINNED_HEADER_RELEASE_HYSTERESIS_PX = 8;

/**
 * The pinned header's height before it has ever been measured: one clamped
 * line of user text plus the header's padding. Only the first resolve uses
 * it; every later one reads the last measured height.
 */
const PINNED_HEADER_ESTIMATED_PX = 48;

/**
 * Height reserved above the first row for the scroll-back loading indicator.
 * Fixed in both states, so the indicator toggling never moves the rows.
 */
const TIMELINE_HEADER_PX = 32;

export function isToolOnlyAssistantMessage(message: Message): boolean {
  if (message.role !== MessageRole.ASSISTANT) return false;
  if (message.displayStyle) return false;
  if (message.attachments?.length) return false;

  const blocks = message.contentBlocks || [];
  let hasToolCall = false;

  for (const block of blocks) {
    if (block.type === ContentBlockType.TOOL_CALL) {
      if (block.toolName === "ask_user" || isWaitForTool(block.toolName)) return false;
      if (block.toolName || block.toolCallId || block.input) {
        hasToolCall = true;
      }
      continue;
    }

    if (block.type === ContentBlockType.TEXT && block.content?.trim()) {
      return false;
    }
  }

  return hasToolCall;
}

type ToolRowSpacingItem = { type: string; message?: Message };

export interface ToolRowSpacing {
  compact: boolean;
  compactBefore: boolean;
  compactAfter: boolean;
}

export function getToolRowSpacing(
  items: readonly ToolRowSpacingItem[],
  index: number,
): ToolRowSpacing {
  const item = items[index];
  const previousItem = index > 0 ? items[index - 1] : undefined;
  const nextItem = index < items.length - 1 ? items[index + 1] : undefined;
  const isToolOnlyRow = item?.type === "message" && item.message && isToolOnlyAssistantMessage(item.message);
  const compactBefore = Boolean(
    isToolOnlyRow &&
      previousItem?.type === "message" &&
      previousItem.message &&
      isToolOnlyAssistantMessage(previousItem.message),
  );
  const compactAfter = Boolean(
    isToolOnlyRow &&
      nextItem?.type === "message" &&
      nextItem.message &&
      isToolOnlyAssistantMessage(nextItem.message),
  );

  return {
    compact: compactBefore || compactAfter,
    compactBefore,
    compactAfter,
  };
}

/** A person's own message: role USER, and not another agent's mail. */
function isUserTurn(item: ToolRowSpacingItem | undefined): boolean {
  return Boolean(
    item?.type === "message" &&
      item.message &&
      item.message.role === MessageRole.USER &&
      !isAgentMessage(item.message),
  );
}

type TurnItem = ToolRowSpacingItem & {
  workflow?: { thread?: string };
  slice?: Pick<MessageSlice, "role" | "chrome">;
};

/** Where one row sits in the conversation's turns: see rowTurns. */
interface RowTurn {
  /** The id of the person's message that opened the row's turn; null before the first one loaded. */
  turn: string | null;
  /** The row's thread; undefined when it has none. */
  thread: string | undefined;
  /** The person's message that opens `turn`. */
  opener: boolean;
  /** A message or fold of work on a known thread: part of that thread's answer to `turn`. */
  joins: boolean;
}

/**
 * Each row's turn and thread, by identity rather than by its neighbours.
 *
 * A turn is opened by a person's message and named by its id. Every row up to
 * the next person's message belongs to it, on whatever thread it is: the
 * timeline orders rows by time, so that is the prompt the row answers. The
 * rows above the first prompt loaded form one turn too (`null`), whose prompt
 * is in a page not loaded yet.
 *
 * A row's thread is its workflow's thread, or its message's when it has no
 * workflow (the builder derives one from the other, so they agree).
 *
 * A message or a fold of work on a known thread JOINS its turn: it is part of
 * that thread's answer to the prompt. Every other row is NEUTRAL — a divider,
 * a handoff, an error, an info, a run output, and any row whose thread is
 * unknown. A neutral row neither joins a turn nor ends one: it never continues
 * a thread's answer, so it can neither move that answer's actions row nor hide
 * it, and nothing continues it either.
 */
function rowTurns(items: readonly TurnItem[]): RowTurn[] {
  let turn: string | null = null;
  return items.map((item) => {
    const opener = isUserTurn(item);
    if (opener && item.message) turn = item.message.id;
    const thread = item.workflow?.thread || item.message?.thread || undefined;
    const joins = !opener && thread !== undefined && (item.type === "message" || item.type === "work");
    return { turn, thread, opener, joins };
  });
}

/**
 * The space above each transcript row: the turn rhythm (§2.2 of the chat
 * design). It is row padding, so the virtualizer measures it.
 *
 *   a person's message after anything           pt-8  (30px)
 *   the first row after it                      pt-5  (18.75px)
 *   every later row in the same turn            pt-3  (11.25px)
 *   a detailed run of one thread's tool-only    pt-1  (one run, not a turn each)
 *     messages
 *   the first row                               none: the header band is above it
 *
 * A run is one thread's: a tool-only message from another thread between two
 * of them starts a run of its own rather than tightening theirs.
 */
export function turnRhythm(items: readonly TurnItem[]): string[] {
  const rows = rowTurns(items);
  return rows.map((row, index) => {
    if (index === 0) return "";
    if (row.opener) return "pt-8";
    const previous = rows[index - 1];
    if (previous.opener) return "pt-5";
    const sameRun = row.joins && previous.joins && row.thread === previous.thread;
    if (sameRun && getToolRowSpacing(items, index).compactBefore) return "pt-1";
    return "pt-3";
  });
}

/**
 * Whether each row ends its part of a turn, and so carries the actions row
 * (§2.1 of the chat design: one per exchange). Only one row of a part does,
 * so an answer split by its work is not followed by a reserved row per part.
 *
 *   a person's message   ends its turn while nothing has joined it yet: the
 *                        latest prompt with no answer, or a send that failed.
 *                        Once any thread answers, the answer carries them.
 *   any other row        ends its thread's part of the turn when no later row
 *                        of that thread joins the same turn. Other threads'
 *                        rows, and neutral rows (see rowTurns), between them
 *                        change nothing.
 *   a row with no thread is its own end: nothing can continue it.
 *
 * Only a row that draws the actions row can end a part (carriesActions): a
 * fold of work, a notice, a card or a slice without the message's chrome that
 * follows the answer joins its turn but leaves the actions under the answer.
 * Ending the part on one of those took the actions off the answer and put
 * them nowhere.
 *
 * `live`: the run is still going. The part the last row belongs to is still
 * being written, so nothing in it ends yet: no actions under an answer that
 * may still grow.
 */
export function turnEnds(items: readonly TurnItem[], { live = false }: { live?: boolean } = {}): boolean[] {
  const rows = rowTurns(items);
  // A thread's part of a turn → the index of its last row to carry actions.
  const partKey = (row: RowTurn) => `${row.turn ?? ""}\u0000${row.thread}`;
  const lastCarrier = new Map<string, number>();
  const answered = new Set<string | null>();
  rows.forEach((row, index) => {
    if (!row.joins) return;
    answered.add(row.turn);
    if (carriesActions(items[index])) lastCarrier.set(partKey(row), index);
  });
  const lastRow = rows[rows.length - 1];
  const openPart = live && lastRow?.joins ? partKey(lastRow) : undefined;
  return rows.map((row, index) => {
    if (row.opener) return !answered.has(row.turn);
    if (row.thread === undefined) return true;
    if (openPart !== undefined && row.joins && partKey(row) === openPart) return false;
    return (lastCarrier.get(partKey(row)) ?? index) <= index;
  });
}

/**
 * Whether a row draws ChatMessage's actions row when it ends its turn: a
 * person's message, or an answer row with the message's chrome. A fold, a
 * notice, a compaction marker, another agent's mail and a slice without the
 * chrome (a surfaced call, an earlier prose slice) never do.
 */
function carriesActions(item: TurnItem | undefined): boolean {
  if (item?.type !== "message" || !item.message) return false;
  const { message } = item;
  if (isAgentMessage(message) || isCompactionMessage(message)) return false;
  // A spoken turn (TRANSCRIPT) is a normal turn; every other style is a notice.
  if (message.displayStyle && message.displayStyle !== DisplayStyle.TRANSCRIPT) return false;
  return !item.slice || Boolean(item.slice.chrome);
}

/**
 * The row whose actions stay on screen: the one that ends the latest turn
 * (the turn the composer would reply to), or none. While the run is live only
 * the last row may hold them, a prompt nothing has answered yet; an answer
 * still being written has none.
 */
export function latestTurnEnd(items: readonly TurnItem[], ends: readonly boolean[], { live = false }: { live?: boolean } = {}): number {
  const rows = rowTurns(items);
  const last = rows.length - 1;
  if (last < 0) return -1;
  if (live) return ends[last] && carriesActions(items[last]) ? last : -1;
  for (let index = last; index >= 0 && rows[index].turn === rows[last].turn; index--) {
    if (ends[index] && carriesActions(items[index])) return index;
  }
  return -1;
}

/**
 * Build lookup maps from WorkflowExecution tree.
 * Returns lookup by workflow ID and by thread.
 */
function buildWorkflowLookups(
  root: WorkflowExecution | undefined,
  chatId: string
): {
  byId: Map<string, WorkflowExecution>;
  byThread: Map<string, WorkflowExecution>;
  displays: Map<string, WorkflowDisplay>;
} {
  const byId = new Map<string, WorkflowExecution>();
  const byThread = new Map<string, WorkflowExecution>();
  const displays = new Map<string, WorkflowDisplay>();

  function index(wf: WorkflowExecution, treeParentThread?: string) {
    byId.set(wf.id, wf);
    // First workflow on a thread wins. Thread-level facts (name, origin) come
    // from the threads table and are identical across every workflow sharing
    // the thread, so later rows have nothing to add.
    if (!byThread.has(wf.thread)) {
      byThread.set(wf.thread, wf);
    }

    const isMain = wf.thread === chatId || wf.thread === "0";
    let name = "Main";
    if (!isMain) {
      if (wf.threadTitle) {
        name = formatNodeId(wf.threadTitle);
      } else if (wf.spawnedByNodeId) {
        name = formatNodeId(wf.spawnedByNodeId);
      } else {
        name = "Thread";
      }
    }

    // Origin comes from the threads table, which owns thread identity, and is
    // NOT NULL there — every one of the 703 threads in a real database has a
    // value. So an empty origin here is never "this thread predates the
    // column"; it means the value was lost somewhere between the row and this
    // component, and the only honest thing to do is say so.
    //
    // There used to be a fallback of `isMain ? "main" : forkedFromThread ?
    // "fork" : "node"`. It could not produce "spawn" at all, so a spawned
    // sub-agent whose origin went missing was silently relabelled a node
    // thread — which made isSpawn false and dumped the entire sub-agent
    // transcript inline into the parent chat. The guess looked like a safety
    // net and was actually the bug report.
    const origin = wf.origin as ThreadOrigin;
    if (!origin) {
      logger.error(
        "[InterleavedTimeline] Workflow arrived with no thread origin; spawned threads will render inline",
        { workflowId: wf.id, thread: wf.thread, chatId },
      );
    }

    // Use authoritative parentThread from backend (thread table), fall back to tree-derived
    const parentThread = wf.parentThread || treeParentThread;

    displays.set(wf.thread, {
      id: wf.id,
      thread: wf.thread,
      name,
      color: getThreadColor(wf.thread, isMain),
      parentThread,
      isMain,
      origin,
      isSpawn: isSpawnOrigin(origin),
    });

    for (const child of wf.children) {
      index(child, wf.thread);
    }
  }

  if (root) {
    index(root);
  }

  return { byId, byThread, displays };
}

/**
 * Get workflow display name from workflow_id
 */
function getWorkflowName(wf: WorkflowExecution | undefined): string {
  if (!wf) return "Agent";
  if (wf.threadTitle) return formatNodeId(wf.threadTitle);
  if (wf.spawnedByNodeId) return formatNodeId(wf.spawnedByNodeId);
  return "Agent";
}

/** Transition divider - used for thread starts, handoffs, and routing decisions */
interface TransitionDividerProps {
  icon: "fork" | "new" | "handoff";
  label: string;
  name: string;
  color: string;
  /** Routing decision details, shown before the thread mode icon */
  routingInfo?: { workflow: string; preset: string };
}

const TransitionDivider = memo(function TransitionDivider({
  icon,
  label,
  name,
  color,
  routingInfo,
}: TransitionDividerProps) {
  const Icon = icon === "fork" ? GitBranch : icon === "new" ? Plus : ArrowRightLeft;

  // A quiet sentence, not a rule with a tinted chip: the thread's colour is
  // its dot, the words are muted.
  return (
    <div className="flex min-h-7 items-center gap-2 py-1 text-ui text-muted-foreground">
      <span className="inline-flex size-4 shrink-0 items-center justify-center" aria-hidden="true">
        {routingInfo ? <Route className="size-4" style={{ color }} /> : <Icon className="size-4" style={{ color }} />}
      </span>
      {routingInfo ? (
        <span className="min-w-0 truncate">
          Routed to <span className="text-foreground">{routingInfo.workflow}</span>
          {routingInfo.preset && <span className="text-foreground"> · {routingInfo.preset}</span>}
          <span> · {label}</span>
        </span>
      ) : (
        <span className="min-w-0 truncate">
          <span className="font-medium text-foreground">{name}</span> <span>{label}</span>
        </span>
      )}
    </div>
  );
});

/** A stable default: the simplified pass is memoized on the approvals list. */
const NO_APPROVALS: Approval[] = [];

export const InterleavedTimeline = memo(function InterleavedTimeline({
  messages,
  approvals = NO_APPROVALS,
  errorEvents = [],
  infoEvents = [],
  runOutputs = [],
  chatId,
  workflowExecution,
  selectedThreads,
  isStreaming = false,
  onCall = false,
  callScreen = false,
  onAtBottomStateChange,
  footer,
  onSelectThread,
  onResumeFollow,
  onLoadOlderMessages,
  isLoadingOlderMessages = false,
  hasOlderMessages = false,
  pinnedPromptSlot = null,
}: InterleavedTimelineProps) {
  const activeThreads = useActiveThreads(chatId);
  const { mode: threadMode } = useChatThreadMode();
  const simplified = threadMode === "simplified";

  const detailedTimelineItems = useMemo((): TimelineItem[] => {
    // Build workflow lookups from execution tree
    const { byId, displays } = buildWorkflowLookups(workflowExecution, chatId);

    // Augment displays with streaming data (router decisions, titles, spawn status)
    for (const at of activeThreads) {
      const existing = displays.get(at.thread);
      if (existing) {
        if (at.router_decision && !existing.routerDecision) {
          existing.routerDecision = at.router_decision;
        }
        if (at.thread_title && existing.name === "Thread") {
          existing.name = formatNodeId(at.thread_title);
        }
        // The stream carries origin only to fill a GAP — a thread whose
        // execution tree has not been fetched yet. It must never override a
        // value that came from the workflow tree, because the tree reads
        // threads.origin (the column that owns thread provenance) while the
        // stream replays historical events that may predate a correction.
        //
        // Concretely: thread announcements are persisted in chat_updates and
        // replayed on reconnect. A thread announced before the spawn-origin
        // overwrite was fixed still has a stale "node" event on disk forever.
        // Letting that event win re-poisoned already-correct threads on every
        // reload, which is why the bug appeared fixed for new chats and stuck
        // for old ones.
        if (at.origin && !existing.origin) {
          existing.origin = at.origin;
          existing.isSpawn = isSpawnOrigin(at.origin);
        }
      }
    }

    // Create default display for main thread if no workflow execution yet
    if (!displays.has(chatId)) {
      displays.set(chatId, {
        id: chatId,
        thread: chatId,
        name: "Main",
        color: getThreadColor(chatId, true),
        isMain: true,
        origin: "main",
        isSpawn: false,
      });
    }

    // Thread visibility check
    const showAll = !selectedThreads || selectedThreads.size === 0;
    const isVisible = createThreadVisibilityCheck(chatId, selectedThreads);

    const items: TimelineItem[] = [];
    const seenThreads = new Set<string>();
    const lastWorkflowByThread = new Map<string, string>();
    const seenAssistantOnThread = new Set<string>();

    // Canonical order: per-thread ordinal, threads interleaved by clamped
    // time (lib/messageOrder). Raw createdAt is not trustworthy for ordering.
    const sorted = sortMessagesForDisplay(messages, chatId);

    for (const msg of sorted) {
      // TOOL-role messages carry only tool_result blocks; their content is
      // joined into the assistant tool-call cards at read time (via the store's
      // normalized tool-result index). Rendering them standalone would
      // synthesize empty-input duplicate cards (see ChatContainer/ChatPresenter
      // which filter the same way).
      if (msg.role === MessageRole.TOOL) continue;

      // Thread defaults to chatId (main thread) if not set
      const thread = msg.thread || chatId;
      if (!isVisible(thread)) continue;

      // Get workflow display info for this thread
      let display = displays.get(thread);
      if (!display) {
        // Thread exists but wasn't in workflow tree - create minimal display
        // Resolve name and spawn status from activeThreads streaming data
        const isMain = thread === chatId || thread === "0";
        const activeThread = activeThreads.find(at => at.thread === thread);
        const resolvedName = !isMain ? resolveThreadNameFromActiveThreads(thread, activeThreads) : undefined;
        const routerDec = !isMain ? resolveRouterDecisionFromActiveThreads(thread, activeThreads) : undefined;
        // Same rule as the workflow-tree path above: do not invent an origin.
        // `activeThreads` is LIVE streaming state, so it is empty for every
        // historical thread — defaulting to "node" here meant any spawned
        // thread not currently running was reported as a node thread and
        // rendered inline. Main is the one case we can assert from identity
        // rather than guess, because the main thread IS the chat.
        const streamedOrigin = isMain
          ? "main"
          : activeThread?.origin;
        if (!streamedOrigin) {
          logger.error(
            "[InterleavedTimeline] Thread has messages but no workflow row and no live origin; cannot classify it",
            { thread, chatId },
          );
          // SKIP the thread rather than fabricating a display for it. The log
          // above says the thread cannot be classified; continuing anyway
          // built a WorkflowDisplay with `origin: undefined`, which violates
          // the type and — worse — silently rendered an unclassifiable thread
          // as though it were a node thread. Every field below depends on an
          // origin we do not have.
          continue;
        }
        display = {
          id: thread,
          thread,
          name: isMain ? "Main" : (resolvedName || "Thread"),
          color: getThreadColor(thread, isMain),
          isMain,
          origin: streamedOrigin,
          isSpawn: isSpawnOrigin(streamedOrigin),
          routerDecision: routerDec,
        };
        displays.set(thread, display);
      }

      // In "preview" mode, spawn thread messages render inside the tool call instead
      // Only skip when viewing all threads — if a spawn thread is explicitly selected, show its messages
      // The simplified thread always previews: a sub-agent's whole transcript
      // inline is exactly the noise that mode exists to fold away.
      const shouldCollapseSpawn =
        display.isSpawn && (simplified || getSpawnDisplayMode() === "preview") && showAll;

      if (shouldCollapseSpawn) continue;

      // Thread start: first time seeing a non-main thread
      let justStarted = false;
      if (!display.isMain && !seenThreads.has(thread)) {
        seenThreads.add(thread);
        justStarted = true;

        const parentDisplay = display.parentThread
          ? displays.get(display.parentThread)
          : displays.get(chatId);

        items.push({
          type: "thread-start",
          workflow: display,
          parentName: parentDisplay?.name || "Main",
        });
      }

      // Handoff: workflow_id changed on same thread
      const currentWorkflowId = msg.workflowId;
      const lastWorkflowId = lastWorkflowByThread.get(thread);
      const hasSeenAssistant = seenAssistantOnThread.has(thread);

      // Show handoff if:
      // - workflow changed
      // - not just forked (fork already shows the workflow)
      // - for non-main: only after we've seen assistant responses (skip setup user messages)
      const isHandoff =
        currentWorkflowId &&
        lastWorkflowId &&
        currentWorkflowId !== lastWorkflowId &&
        !justStarted &&
        (display.isMain || hasSeenAssistant);

      if (isHandoff) {
        const newWorkflow = byId.get(currentWorkflowId);
        items.push({
          type: "handoff",
          toName: getWorkflowName(newWorkflow),
          color: display.color,
          key: `handoff-${msg.id}`,
        });
      }

      // Track state
      if (currentWorkflowId) {
        lastWorkflowByThread.set(thread, currentWorkflowId);
      }
      if (msg.role === MessageRole.ASSISTANT) {
        seenAssistantOnThread.add(thread);
      }

      // Skip hidden messages — these are for LLM context only, not shown to users.
      if (msg.displayStyle === DisplayStyle.HIDDEN) continue;

      // Skip assistant messages with no visible content — they render as zero-height
      // rows, which the virtualizer measures and positions for nothing.
      // Compaction and display_style messages have their own renderers and are always visible.
      if (
        msg.role === MessageRole.ASSISTANT &&
        !msg.displayStyle &&
        (!msg.attachments || msg.attachments.length === 0)
      ) {
        if (!msg.contentBlocks?.length) continue;
        // Check if any block has actual visible content. An ask_user call
        // always does: ChatMessage renders every one as its own card.
        const hasVisibleContent = msg.contentBlocks.some(
          (b) => Boolean(b.content || b.toolName || b.toolCallId || b.input),
        );
        if (!hasVisibleContent) continue;
      }

      // Add message
      items.push({
        type: "message",
        message: msg,
        workflow: display,
      });
    }

    // Insert error events at correct positions based on timestamp.
    //
    // Scoped to the visible thread, exactly like messages above.
    // Without this an error was chat-global: a single "Paused: no machine is
    // connected" from the main thread rendered inside EVERY thread of the chat,
    // including spawns that started 12h later and never saw the outage.
    //
    // An error with no thread is a main-thread error, exactly like a message
    // with no thread (see errorThread).
    //
    // Concurrent identical failures across SEVERAL visible threads collapse to
    // one row carrying a count. They stay separate rows in the store and the
    // database, where they really are separate events; this is derived render
    // state only. See groupVisibleErrors.
    const streamedOrigins = new Map(activeThreads.map((thread) => [thread.thread, thread.origin]));
    const errorGroups = groupVisibleErrors(errorEvents, {
      isVisible: (thread) => {
        if (!isVisible(thread)) return false;
        if (!thread) return true;
        // A sub-agent's retry belongs in its own thread, even when detailed
        // mode shows its ordinary messages inline. Prefer persisted origin.
        const origin = displays.get(thread)?.origin ?? streamedOrigins.get(thread);
        return !isSpawnOrigin(origin) || selectedThreads?.has(thread) === true;
      },
      collapseAcrossThreads: showAll || (selectedThreads?.size ?? 0) > 1,
    });

    for (const group of errorGroups) {
      const error = group.error;
      const errorTime = new Date(error.timestamp).getTime();

      const insertIdx = insertionIndex(items, errorTime);

      // An error older than every loaded message happened somewhere in the
      // history not loaded yet. Its place is among those messages, not stacked
      // above the first one loaded: every such error used to pile up there.
      // It stays in the store and takes its place once the scroll-back page
      // holding that history loads (ListMessagesResponse.errors).
      if (insertIdx === 0 && hasOlderMessages && items.length > 0) continue;

      items.splice(insertIdx, 0, {
        type: "error",
        error,
        errors: group.errors,
      });
    }

    // Insert info events at correct positions based on timestamp
    for (const info of infoEvents) {
      const infoTime = new Date(info.timestamp).getTime();

      items.splice(insertionIndex(items, infoTime), 0, {
        type: "info",
        info,
      });
    }

    // Insert run outputs at correct positions based on timestamp
    for (const runOutput of runOutputs) {
      const runOutputTime = new Date(runOutput.timestamp).getTime();

      items.splice(insertionIndex(items, runOutputTime), 0, {
        type: "run_output",
        runOutput,
      });
    }

    return items;
  }, [messages, chatId, workflowExecution, selectedThreads, errorEvents, infoEvents, runOutputs, activeThreads, hasOlderMessages, simplified]);

  // Simplified mode folds each run of non-text work into one row (see
  // simplifiedTurns.ts). The reader memoizes per message object, so the pass
  // stays a cheap linear walk on every streamed delta.
  const segmentReader = useMemo(() => createSegmentReader(), []);
  // Some calls leave their fold when a result or an approval arrives (a
  // deploy's card, a call waiting on the user), so the pass follows both.
  const toolResultsByCallId = useToolResultsByCallId(chatId);
  const isSurfaced = useMemo(
    () => createSurfacedPredicate(toolResultsByCallId, approvals),
    [toolResultsByCallId, approvals],
  );
  // Fold keys outlive each rebuild, so a scroll-back page that brings the
  // older half of the run at the top does not rename its fold (FoldKeys).
  const foldKeys = useMemo(() => createFoldKeys(), []);
  const timelineItems = useMemo((): TimelineItem[] => {
    if (!simplified) return detailedTimelineItems;
    return buildSimplifiedTimeline(detailedTimelineItems, {
      segmentsOf: segmentReader,
      workflowOf: (item) => item.workflow,
      isSurfaced,
      foldKeys,
    }) as TimelineItem[];
  }, [simplified, detailedTimelineItems, segmentReader, isSurfaced, foldKeys]);

  // The fold still being worked on: the last row, while streaming. Its own
  // surfaced content renders inside it, so anything after it — the agent's
  // prose included — means the run is over. Its header shows live status and
  // an elapsed timer.
  const liveWorkIndex = useMemo(() => {
    if (!simplified || !isStreaming) return -1;
    const last = timelineItems.length - 1;
    return timelineItems[last]?.type === "work" ? last : -1;
  }, [simplified, isStreaming, timelineItems]);

  // Per row, in one pass over the turns: which rows carry the actions row,
  // and the space above each.
  const turnEndByRow = useMemo(() => turnEnds(timelineItems, { live: isStreaming }), [timelineItems, isStreaming]);
  // The row whose actions stay on screen: the end of the latest turn, which
  // is not always the last row (a notice or a fold can follow the answer).
  const latestEndIndex = useMemo(
    () => (onCall ? -1 : latestTurnEnd(timelineItems, turnEndByRow, { live: isStreaming })),
    [timelineItems, turnEndByRow, isStreaming, onCall],
  );
  const rhythmByRow = useMemo(() => turnRhythm(timelineItems), [timelineItems]);

  // `timelineItems` IS the list the virtualizer renders. There is deliberately
  // no per-row wrapper carrying `key`/`isLast`: both are derivable from the
  // item itself, and materializing them meant spreading a fresh object for
  // EVERY row in the conversation — not just the visible ones — on every
  // rebuild. The timeline rebuilds on every streamed delta, so that was the
  // whole transcript re-allocated 10-50 times a second, and it handed every
  // row a new `item` prop identity even when nothing about that row changed.
  //
  // `isLast` is decided at render time by comparing the row's index against
  // this one.
  const lastItemIndex = timelineItems.length - 1;

  // Build user-message layer index: for each item index, which user message index is its "layer header"
  const userMessageForItem = useMemo(() => {
    const mapping: (number | null)[] = [];
    let currentUserIdx: number | null = null;

    for (let i = 0; i < timelineItems.length; i++) {
      const item = timelineItems[i];
      if (
        item.type === "message" &&
        item.message.role === MessageRole.USER &&
        !isAgentMessage(item.message)
      ) {
        currentUserIdx = i;
      }
      mapping.push(currentUserIdx);
    }
    return mapping;
  }, [timelineItems]);

  // Track visible range for pinned user message
  const [pinnedUserMessageIdx, setPinnedUserMessageIdx] = useState<number | null>(null);

  // The pinned header's height: the line a user message has to slide under
  // to be pinned, and the clearance a jump leaves above its target.
  //
  // Held while the header is hidden, and only ever raised. The decision must
  // not read a geometry the decision itself produces: a line that fell to 0
  // with the header gone made the first message look scrolled away the moment
  // the header left, and a shorter header (an attachment-only message) would
  // otherwise move the line and flip the very swap that showed it.
  const [measuredPinnedHeaderPx, setMeasuredPinnedHeaderPx] = useState<number | null>(null);
  // In the top bar, the pin covers none of the transcript: a message is
  // scrolled away once it passes the transcript's own top edge.
  const pinnedHeaderLine = pinnedPromptSlot ? 0 : measuredPinnedHeaderPx ?? PINNED_HEADER_ESTIMATED_PX;

  // --- Per-thread scroll position memory ---
  // Derive a stable key for the current thread filter
  const threadKey = useMemo(() => {
    if (!selectedThreads || selectedThreads.size === 0) return "__all__";
    return Array.from(selectedThreads).sort().join(",");
  }, [selectedThreads]);

  // --- Scrolling ---
  //
  // A native scroller, virtualized by @tanstack/react-virtual and anchored to
  // the end. The virtualizer is the ONLY writer of scrollTop while rows
  // change, and it corrects before paint — see useTimelineVirtualizer.ts for
  // why that replaced react-virtuoso.
  const getTimelineItemKey = useCallback(
    (index: number) => timelineItemKey(timelineItems[index]),
    [timelineItems],
  );
  // Floating chrome (the mobile chat screen) overlays the scroller's top and
  // bottom edges; its measured heights become part of the virtual space, so
  // the first row starts below the top bar and the last ends above the
  // composer. Both 0 where the chrome docks.
  const floatingChrome = useFloatingChrome();
  const chromeInsets = useFloatingChromeInsets();
  const timeline = useTimelineVirtualizer({
    count: timelineItems.length,
    getItemKey: getTimelineItemKey,
    paddingStart: chromeInsets.top + TIMELINE_HEADER_PX,
    scrollPaddingStart: chromeInsets.top + pinnedHeaderLine,
    endInset: chromeInsets.bottom,
    holdEnd: callScreen,
  });
  const { virtualizer, scrollToBottom, atBottom, scroller: scrollerEl } = timeline;
  const scrollerElRef = useRef<HTMLElement | null>(null);
  scrollerElRef.current = scrollerEl;
  // The pinned index the scroll handlers below read. Mirrored in a ref so the
  // per-scroll resolver does not re-subscribe on every change.
  const pinnedUserMessageIdxRef = useRef<number | null>(null);
  const setScrollerEl = timeline.scrollerRef;

  // Report at-bottom upward for the scroll-to-bottom button.
  useEffect(() => {
    onAtBottomStateChange?.(atBottom);
  }, [atBottom, onAtBottomStateChange]);

  // Expose "scroll to bottom and resume following" to the parent's button and
  // to the composer's send.
  useEffect(() => {
    onResumeFollow?.(scrollToBottom);
  }, [onResumeFollow, scrollToBottom]);

  // A thread switch rebuilds the list from different rows: start it at the
  // bottom, following, and drop the pin (its index named a row in the old
  // list, which is a different row — or no row — in this one).
  const previousThreadKeyRef = useRef(threadKey);
  useEffect(() => {
    if (previousThreadKeyRef.current === threadKey) return;
    previousThreadKeyRef.current = threadKey;
    pinnedUserMessageIdxRef.current = null;
    setPinnedUserMessageIdx(null);
    scrollToBottom();
  }, [threadKey, scrollToBottom]);

  // --- Pinned user-message header ---
  //
  // Resolved from measured row geometry, re-run on every scroll and whenever
  // the row-to-section mapping changes (rows inserted above shift indices) or
  // the header's measured height moves the line.
  const applyPinnedUserMessage = useCallback(() => {
    const scroller = scrollerElRef.current;
    if (!scroller) return;
    const nextPinned = resolvePinnedUserMessage({
      rows: measureRows(scroller),
      userMessageForItem,
      // Rows are measured from the scroller's top edge, which floating
      // chrome puts under the top bar: the header hangs below the bar.
      line: chromeInsets.top + pinnedHeaderLine,
      previousPinned: pinnedUserMessageIdxRef.current,
      releaseHysteresisPx: PINNED_HEADER_RELEASE_HYSTERESIS_PX,
    });
    if (nextPinned !== pinnedUserMessageIdxRef.current) {
      pinnedUserMessageIdxRef.current = nextPinned;
      setPinnedUserMessageIdx(nextPinned);
    }
  }, [userMessageForItem, pinnedHeaderLine, chromeInsets.top]);

  // Scroll-back paging: load the next page when the reader is near the top.
  // Prepending needs no compensation here — the virtualizer is anchored to
  // the end, so rows prepended above hold the row being read in place.
  //
  // A scroll event is not enough to drive this. At scrollTop 0 the browser
  // emits none, a page can land without moving the reader out of the zone, and
  // a gesture that ends mid-fetch is never looked at again. So the one check,
  // maybeLoadOlder, is also run whenever its inputs change (loading flips off,
  // history appears, rows arrive) and on upward input at the very top.
  const LOAD_OLDER_WITHIN_PX = 400;
  const virtualizerRef = useRef(virtualizer);
  virtualizerRef.current = virtualizer;
  const loadOlderStateRef = useRef({ hasOlderMessages, isLoadingOlderMessages, onLoadOlderMessages });
  loadOlderStateRef.current = { hasOlderMessages, isLoadingOlderMessages, onLoadOlderMessages };

  const maybeLoadOlder = useCallback(() => {
    const scroller = scrollerElRef.current;
    const older = loadOlderStateRef.current;
    if (!scroller || !older.onLoadOlderMessages) return;
    if (!older.hasOlderMessages || older.isLoadingOlderMessages) return;
    // Not scrollTop: a page just added may still be held back above it.
    if (distanceFromStart(scroller, virtualizerRef.current) >= LOAD_OLDER_WITHIN_PX) return;
    older.onLoadOlderMessages();
  }, []);

  // A fetch that fails leaves hasMore alone and just stops loading, which the
  // re-check effect below would read as "load again" — forever. So that effect
  // only chains off a load that made progress: the message count at the start
  // of the last load is remembered, and until the list differs from it the
  // effect holds off. The reader's own input (scroll, wheel, touch, the
  // button) clears the memory, which also makes a retry deliberate.
  const loadStartCountRef = useRef<number | null>(null);
  const userLoadOlder = useCallback(() => {
    loadStartCountRef.current = null;
    maybeLoadOlder();
  }, [maybeLoadOlder]);

  useEffect(() => {
    if (isLoadingOlderMessages) loadStartCountRef.current = messages.length;
    // Only the flag flipping starts a load; the count is read as of then.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isLoadingOlderMessages]);

  useEffect(() => {
    const scroller = scrollerEl;
    if (!scroller) return;
    let frame: number | null = null;
    const onScroll = () => {
      if (frame !== null) return;
      // One measurement per frame however many scroll events arrive.
      frame = requestAnimationFrame(() => {
        frame = null;
        applyPinnedUserMessage();
        userLoadOlder();
      });
    };
    scroller.addEventListener("scroll", onScroll, { passive: true });
    return () => {
      scroller.removeEventListener("scroll", onScroll);
      if (frame !== null) cancelAnimationFrame(frame);
    };
  }, [applyPinnedUserMessage, userLoadOlder, scrollerEl]);

  // Re-check when the state the check reads changes. Deferred a frame so the
  // virtualizer's prepend correction has moved scrollTop before it is read.
  useEffect(() => {
    if (!scrollerEl) return;
    const frame = requestAnimationFrame(() => {
      if (loadStartCountRef.current === messages.length) return;
      maybeLoadOlder();
    });
    return () => cancelAnimationFrame(frame);
  }, [scrollerEl, maybeLoadOlder, isLoadingOlderMessages, hasOlderMessages, messages.length, timelineItems.length]);

  // Pulling further up while already at the top produces no scroll event.
  useEffect(() => {
    const scroller = scrollerEl;
    if (!scroller) return;
    let touchY: number | null = null;
    const onWheel = (event: WheelEvent) => {
      if (event.deltaY < 0 && scroller.scrollTop <= 0) userLoadOlder();
    };
    const onTouchStart = (event: TouchEvent) => {
      touchY = event.touches[0]?.clientY ?? null;
    };
    const onTouchMove = (event: TouchEvent) => {
      const y = event.touches[0]?.clientY;
      if (touchY === null || y === undefined) return;
      if (y > touchY && scroller.scrollTop <= 0) userLoadOlder();
      touchY = y;
    };
    scroller.addEventListener("wheel", onWheel, { passive: true });
    scroller.addEventListener("touchstart", onTouchStart, { passive: true });
    scroller.addEventListener("touchmove", onTouchMove, { passive: true });
    return () => {
      scroller.removeEventListener("wheel", onWheel);
      scroller.removeEventListener("touchstart", onTouchStart);
      scroller.removeEventListener("touchmove", onTouchMove);
    };
  }, [scrollerEl, userLoadOlder]);

  // Re-resolve the pin when the mapping or the line changes, not only on
  // scroll: a reply arriving while you sit still inserts rows and shifts every
  // index.
  useEffect(() => {
    applyPinnedUserMessage();
  }, [applyPinnedUserMessage]);

  // Jumps go through the virtualizer, not the DOM: the target row is usually
  // not rendered. Moving off the end is itself what stops following.
  const handleJumpToPinned = useCallback(() => {
    if (pinnedUserMessageIdx === null) return;
    virtualizer.scrollToIndex(pinnedUserMessageIdx, { align: "start", behavior: "auto" });
  }, [pinnedUserMessageIdx, virtualizer]);

  // Get the pinned user message data
  const pinnedMessage = pinnedUserMessageIdx !== null ? timelineItems[pinnedUserMessageIdx] : null;
  const pinnedUserMsg = !callScreen && pinnedMessage?.type === "message" ? pinnedMessage.message : null;

  // Jump to a specific message, e.g. from a chat-search hit. The target is
  // usually not rendered, so the jump is by index through the virtualizer.
  // Keyed by row, not message: in the simplified thread one message can yield
  // several rows, and only the one the jump landed on should ring.
  const [highlightedRowKey, setHighlightedRowKey] = useState<string | null>(null);

  useEffect(() => {
    const handleScrollToMessage = (event: Event) => {
      const messageId = (event as CustomEvent<{ messageId?: string }>).detail?.messageId;
      if (!messageId) return;
      // In the simplified thread a message may be cut into prose rows and
      // folded work. A hit lands on its first prose row (search matches
      // text), or else on the fold that holds it.
      let index = timelineItems.findIndex(
        (item) => item.type === "message" && item.message.id === messageId,
      );
      if (index === -1) {
        index = timelineItems.findIndex(
          (item) =>
            item.type === "work" && (
              item.work.parts.some((part) => part.message.id === messageId) ||
              Boolean(item.work.events?.some((event) => event.message.id === messageId))
            ),
        );
      }
      // Not in the loaded window — the message lives in a page we have not
      // fetched yet, so there is nothing to scroll to.
      if (index === -1) return;
      virtualizer.scrollToIndex(index, { align: "center", behavior: "auto" });
      setHighlightedRowKey(timelineItemKey(timelineItems[index]));
      // Tell the requester to stop retrying; it cannot observe this otherwise.
      acknowledgeScrollToMessage(messageId);
    };

    window.addEventListener("scroll-to-message", handleScrollToMessage);
    return () => window.removeEventListener("scroll-to-message", handleScrollToMessage);
  }, [timelineItems, virtualizer]);

  // Clear the highlight once it has had time to register visually.
  useEffect(() => {
    if (!highlightedRowKey) return;
    const timer = setTimeout(() => setHighlightedRowKey(null), 2000);
    return () => clearTimeout(timer);
  }, [highlightedRowKey]);

  // "Focus the conversation" — hands the transcript keyboard focus so it can
  // be scrolled and read without the mouse.
  useEffect(() => {
    const handleFocusTranscript = () => {
      const scroller = scrollerElRef.current;
      if (!scroller) return;
      scroller.focus({ preventScroll: true });
    };
    window.addEventListener("focus-transcript", handleFocusTranscript);
    return () => window.removeEventListener("focus-transcript", handleFocusTranscript);
  }, []);

  const timelineContainerRef = useRef<HTMLDivElement>(null);
  // The same shell as state, for the pinned prompt's width subscription: the
  // shell mounts only once there are rows, after the first render.
  const [timelineShellEl, setTimelineShellEl] = useState<HTMLDivElement | null>(null);
  const setTimelineShell = useCallback((el: HTMLDivElement | null) => {
    timelineContainerRef.current = el;
    setTimelineShellEl(el);
  }, []);
  const pinnedPromptForm = usePinnedPromptForm(timelineShellEl);

  // Publish the pinned header's height: per-message hover toolbars stick below
  // it, and it is the crossing line the pin resolver measures against.
  //
  // The CSS variable tracks the header as it is — toolbars stick at the very
  // top when there is no header. The resolver's line keeps the tallest height
  // seen (see measuredPinnedHeaderPx). A 0 is a pane not laid out, not a
  // header with no height, so it never lowers anything.
  const pinnedHeaderRef = useRef<HTMLDivElement>(null);
  useEffect(() => {
    const shell = timelineContainerRef.current;
    if (!shell) return;

    const header = pinnedHeaderRef.current;
    if (!header) {
      shell.style.removeProperty("--chat-pinned-header-h");
      return;
    }

    const publish = () => {
      const height = header.offsetHeight;
      shell.style.setProperty("--chat-pinned-header-h", `${height}px`);
      if (height > 0) {
        setMeasuredPinnedHeaderPx((tallest) =>
          tallest === null || height > tallest ? height : tallest,
        );
      }
    };
    publish();

    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(publish);
    observer.observe(header);
    return () => observer.disconnect();
    // The form swaps the header element (overlay <-> strip <-> none), so it
    // re-publishes too.
  }, [pinnedUserMsg, pinnedPromptForm]);

  // The scroll edge (§4.3): tell the floating frame whether content is
  // scrolled under the top bar and whether more continues under the composer,
  // so each bar shows its hairline only then. A visible pinned prompt hangs
  // from the bar and carries the edge itself, so the bar's own hairline stays
  // off — one edge under both, not one between them. Read on every scroll
  // (the frame writes attributes only on a change, never React state).
  const pinnedHeaderShown = !!pinnedUserMsg && pinnedPromptForm !== "hidden" && !pinnedPromptSlot;
  const reportScrollEdges = floatingChrome?.reportScrollEdges;
  useEffect(() => {
    if (!reportScrollEdges || !scrollerEl) return;
    const report = () =>
      reportScrollEdges({
        top: scrollerEl.scrollTop > 0 && !pinnedHeaderShown,
        bottom: scrollerEl.scrollHeight - scrollerEl.clientHeight - scrollerEl.scrollTop > END_THRESHOLD_PX,
      });
    report();
    scrollerEl.addEventListener("scroll", report, { passive: true });
    return () => {
      scrollerEl.removeEventListener("scroll", report);
      reportScrollEdges({ top: false, bottom: false });
    };
    // atBottom and the insets move the end without a scroll event of our
    // own (a row streamed in while scrolled up, the composer grew).
  }, [reportScrollEdges, scrollerEl, pinnedHeaderShown, atBottom, chromeInsets.top, chromeInsets.bottom]);

  const callLines = useMemo(
    () => (callScreen ? lineAges(timelineItems.map((item) => item.type === "message" && isSpoken(item.message))) : null),
    [callScreen, timelineItems],
  );

  // `index` is a plain index into timelineItems.
  const renderItem = useCallback((index: number, item: TimelineItem) => {
    if (item.type === "thread-start") {
      const isFork = item.workflow.origin === "fork";
      const label = isFork ? `forked from ${item.parentName}` : `from ${item.parentName}`;
      return (
        <TransitionDivider
          icon={isFork ? "fork" : "new"}
          label={label}
          name={item.workflow.name}
          color={item.workflow.color}
          routingInfo={item.workflow.routerDecision}
        />
      );
    }

    if (item.type === "handoff") {
      return (
        <TransitionDivider
          icon="handoff"
          label="handoff"
          name={item.toName}
          color={item.color}
        />
      );
    }

    if (item.type === "error") {
      return <GroupedErrorRow error={item.error} errors={item.errors} />;
    }

    if (item.type === "info") {
      return (
        <div className="message-content w-full">
          <WorkflowInfoMessage info={item.info} />
        </div>
      );
    }

    if (item.type === "run_output") {
      return <RunStepExecution runOutput={item.runOutput} />;
    }

    // Indents a non-main thread's row under its thread colour.
    const threadRow = (workflow: WorkflowDisplay, children: React.ReactNode) => (
      <div
        className={cn(
          // Colors only — never transition-all. The virtualizer measures row
          // heights with a ResizeObserver, so an animated height reports a new value
          // every frame of the animation and each one triggers a re-measure
          // and a follow-scroll correction.
          "transition-colors",
          !workflow.isMain && "pl-4",
        )}
        style={
          !workflow.isMain
            ? {
                // A hairline in the thread's colour, faded: enough to say
                // which thread a row is on, never a coloured bar.
                borderLeftColor: `color-mix(in srgb, ${workflow.color} 45%, transparent)`,
                borderLeftWidth: 1,
                borderLeftStyle: "solid",
              }
            : undefined
        }
      >
        {children}
      </div>
    );

    if (item.type === "work") {
      return threadRow(
        item.workflow,
        <TurnWorkFold
          work={item.work}
          chatId={chatId}
          approvals={approvals}
          isStreaming={index === liveWorkIndex}
          onSelectThread={onSelectThread}
        />,
      );
    }

    // Message item (both user and assistant)
    const msg = item.message;
    const isLastItem = index === lastItemIndex;

    const lineAge = callLines?.get(index);
    if (lineAge) return <CallLine message={msg} age={lineAge} readingBack={!atBottom} />;

    // Checked before the USER branch: an inter-agent message is role USER for
    // the model, but it is not the human's and must not look like it.
    if (isAgentMessage(msg)) {
      return <AgentMessageCard message={msg} chatId={chatId} onSelectThread={onSelectThread} />;
    }

    if (msg.role === MessageRole.USER) {
      return (
        <ChatMessage
          message={msg}
          approvals={approvals}
          isLatestMessage={index === latestEndIndex}
          chatId={chatId}
          isStreaming={false}
          onSelectThread={onSelectThread}
          turnEnd={turnEndByRow[index]}
        />
      );
    }

    return threadRow(
      item.workflow,
      <>
        {isCompactionMessage(msg) ? (
          <CompactionMessage message={msg} chatId={chatId} />
        ) : isToolUse(msg) ? (
          <ToolUseLine text={msg.contentBlocks[0]?.content ?? ""} />
        ) : msg.displayStyle && msg.displayStyle !== DisplayStyle.TRANSCRIPT ? (
          <SystemNotificationMessage message={msg} />
        ) : (
          <ChatMessage
            message={msg}
            approvals={approvals}
            isLatestMessage={index === latestEndIndex}
            chatId={chatId}
            // The run going on is not the message being written: while its
            // tools or sub-agents work, the last message is finished and
            // keeps its actions.
            isStreaming={isStreaming && isLastItem && msg.streamingState === StreamingState.STREAMING}
            onSelectThread={onSelectThread}
            slice={item.slice}
            turnEnd={turnEndByRow[index]}
          />
        )}
      </>,
    );
  }, [approvals, atBottom, callLines, chatId, isStreaming, lastItemIndex, latestEndIndex, liveWorkIndex, onSelectThread, turnEndByRow]);

  // Wrap each row in the column, with the turn rhythm above it.
  // One virtual row: absolutely positioned at its measured offset, and handed
  // to the virtualizer to measure. The ref is called for every rendered row;
  // the virtualizer watches it with a ResizeObserver from then on.
  const measureRow = virtualizer.measureElement;
  const isMobile = useSurface() === "mobile";
  const dateLabels = useMemo(() => isMobile
    ? transcriptDateLabels(timelineItems.flatMap((item) => item.type === "message" ? [item.message] : []))
    : new Map<string, string>(), [isMobile, timelineItems]);

  // One caption where a voice call begins, not a mark on every spoken turn.
  const spokenStarts = useMemo(
    () => callStarts(timelineItems.flatMap((item) => (item.type === "message" ? [item.message] : []))),
    [timelineItems],
  );

  const renderRow = useCallback((index: number, item: TimelineItem) => {
    // After a search jump, briefly ring the target so the eye can find it —
    // landing mid-conversation with no cue makes the jump feel like it failed.
    const rowKey = timelineItemKey(item);
    const isHighlighted = highlightedRowKey !== null && rowKey === highlightedRowKey;
    // A message's later prose rows (keyed) never repeat its date.
    const dateLabel = item.type === "message" && !item.key && !(callScreen && index === 0) ? dateLabels.get(item.message.id) : undefined;
    const callStart = item.type === "message" && !item.key && !(callScreen && index === 0) && spokenStarts.has(item.message.id);

    return (
      <div
        key={rowKey}
        className="absolute inset-x-0 top-0"
        // No `transform` in JSX: with directDomUpdates the virtualizer writes
        // each row's position in a layout effect after every render (before
        // paint), and caches what it wrote. A JSX transform would be re-applied
        // by React on re-render while that cache believes the DOM is current,
        // leaving the row at a stale offset until the next range change.
        // The virtualizer reads this to map a measured element to its index.
        data-index={index}
        // The pinned header resolves from measured row geometry and needs each
        // row's index into timelineItems.
        {...{ [TIMELINE_ROW_INDEX_ATTR]: index }}
        ref={measureRow}
      >
        {/* A date divider carries its own space, so its row adds none. */}
        <div className={cn(COLUMN_CLASS, !dateLabel && rhythmByRow[index])}>
          {dateLabel && item.type === "message" && (
            <div className="py-4 text-center text-meta text-muted-foreground">
              <time dateTime={item.message.createdAt}>{dateLabel}</time>
            </div>
          )}
          {callStart && (
            <div className="flex items-center justify-center gap-1.5 pb-4 text-meta text-muted-foreground" data-testid="voice-call-caption">
              <Mic className="h-3 w-3" aria-hidden />
              Voice call
            </div>
          )}
          <div
            className={cn(
              isHighlighted &&
                "rounded-lg ring-2 ring-primary/60 transition-shadow duration-500",
            )}
          >
            {renderItem(index, item)}
          </div>
        </div>
      </div>
    );
  }, [callScreen, dateLabels, highlightedRowKey, measureRow, renderItem, rhythmByRow, spokenStarts]);

  if (timelineItems.length === 0) {
    return (
      <div className="p-8 text-center text-muted-foreground">No messages yet</div>
    );
  }

  return (
    <div
      ref={setTimelineShell}
      className="chat-timeline-shell h-full"
      style={{ position: "relative" }}
    >
      {/* Pinned user message overlay.

          pointer-events-none on the overlay is what keeps text selection
          sane. It is absolutely positioned over the transcript and comes
          EARLIER in the DOM than every row, so a drag-select that crossed it
          used to resolve its focus to a point before row 0 — selecting the
          entire conversation above the anchor, including rows scrolled out of
          view. With hit-testing passing through, a drag over it extends the
          selection to the text underneath instead. The Jump-to button opts
          back in, so it stays clickable. */}
      {pinnedUserMsg && pinnedPromptSlot && pinnedPromptForm !== "hidden" &&
        createPortal(
          <button
            type="button"
            onClick={handleJumpToPinned}
            data-testid="pinned-user-message-header"
            data-form="bar"
            aria-label="Jump to your last message"
            title={pinnedPromptFirstLine(messageText(pinnedUserMsg)) || undefined}
            className="inline-flex h-8 min-w-0 max-w-full items-center gap-1.5 rounded-lg px-2 text-ui text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <ArrowUp aria-hidden="true" className="size-3.5 shrink-0" />
            <span className="min-w-0 truncate">
              {pinnedPromptFirstLine(messageText(pinnedUserMsg)) || "Your last message"}
            </span>
          </button>,
          pinnedPromptSlot,
        )}
      {pinnedUserMsg && !pinnedPromptSlot && pinnedPromptForm === "overlay" && (
        <div
          ref={pinnedHeaderRef}
          data-testid="pinned-user-message-header"
          // Fully opaque and elevated: the timeline scrolls underneath, so any
          // translucency here would let message text show through the gaps
          // around the floating bubble.
          className="group/pinned pointer-events-none absolute inset-x-0 z-50 border-b border-border/60 bg-background pt-1 pb-1.5 shadow-md"
          // Directly under a floating top bar; at the top edge otherwise.
          style={{ top: chromeInsets.top }}
        >
          <div>
            <div className={cn(COLUMN_CLASS, "flex items-center gap-2")}>
              <div className="min-w-0 flex-1">
                <ChatMessage
                  message={pinnedUserMsg}
                  approvals={approvals}
                  isLatestMessage={false}
                  chatId={chatId}
                  isStreaming={false}
                  onSelectThread={onSelectThread}
                  pinned
                />
              </div>
              <Tooltip content="Jump to" side="left">
                <button
                  onClick={handleJumpToPinned}
                  className={cn(
                    "pointer-events-auto flex h-6 w-6 shrink-0 items-center justify-center rounded-full border border-primary-foreground/20 bg-primary/90 text-primary-foreground shadow-sm transition-[color,background-color,opacity] duration-200 hover:bg-primary",
                    // The overlay no longer receives hover, so the button
                    // reveals on its own hover and on keyboard focus rather
                    // than on hovering the header.
                    "opacity-40 hover:opacity-100 focus-visible:opacity-100",
                    // No hover on touch: the dimmed rest state would be the
                    // only state, so it stays legible, and 44px to hit.
                    "touch:h-[44px] touch:w-[44px] touch:opacity-90"
                  )}
                  aria-label="Jump to message"
                >
                  <ArrowUp className="w-3 h-3" />
                </button>
              </Tooltip>
            </div>
          </div>
        </div>
      )}
      {/* Pinned prompt, compact width: one line, and the whole line is the
          jump target — a bubble plus a separate button would be ~75px of a
          phone's height for a breadcrumb. Same floating treatment as the top
          bar it hangs from: the same glass under floating chrome (opaque where
          the chrome docks, so transcript text never shows through), and the
          scroll edge's hairline instead of a shadow — it only shows while a
          message is scrolled away, so the edge is always on.

          The selection reasoning above still holds for the wrapper (it stays
          pointer-events-none); the strip itself must take the tap, and at
          36px against the top edge a drag-select rarely starts over it.

          The wrapper is pinned at the visual height (36px + hairline), which
          is what --chat-pinned-header-h and the pin line measure. The button
          inside is a real 44px box overflowing it downward, transparent below
          the strip: a hit area the element itself reports (a pseudo-element
          extension tapped fine but measured 36px), and never upward into the
          top bar. */}
      {pinnedUserMsg && !pinnedPromptSlot && pinnedPromptForm === "strip" && (
        <div
          ref={pinnedHeaderRef}
          data-testid="pinned-user-message-header"
          data-form="strip"
          className={cn(
            "pointer-events-none absolute inset-x-0 z-50 h-[37px] border-b border-border/60",
            floatingChrome ? FLOATING_BAR_SURFACE : "bg-background",
          )}
          style={{ top: chromeInsets.top }}
        >
          <button
            type="button"
            onClick={handleJumpToPinned}
            aria-label="Jump to your last message"
            className={cn(
              // pb-2 keeps the label centered in the visible 36px.
              "pointer-events-auto relative flex h-[44px] w-full select-none items-center gap-2 pb-2 text-left text-xs text-muted-foreground",
              GUTTER_CLASS,
              "transition-colors hover:text-foreground focus-visible:text-foreground",
              "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring",
            )}
          >
            <ArrowUp aria-hidden="true" className="h-3.5 w-3.5 shrink-0" />
            <span className="min-w-0 flex-1 truncate">
              {pinnedPromptFirstLine(messageText(pinnedUserMsg)) || "Your last message"}
            </span>
          </button>
        </div>
      )}
      {/* Scroll-back loading indicator, pinned to the top of the visible
          viewport (not the scroll content) and above the pinned user-message
          header, so it is seen wherever the reader is when a fetch starts. */}
      {isLoadingOlderMessages && (
        <div
          className="pointer-events-none absolute inset-x-0 z-[60] flex justify-center"
          style={{ top: chromeInsets.top + 8 }}
        >
          <div
            role="status"
            aria-live="polite"
            data-testid="older-messages-loading"
            className="flex items-center gap-2 rounded-full border border-border bg-card px-3 py-1 text-xs text-muted-foreground shadow-md"
          >
            <Loader2 className="h-3.5 w-3.5 animate-spin" />
            <span>Loading earlier messages…</span>
          </div>
        </div>
      )}
      <div
        ref={setScrollerEl}
        // On a call few lines sit at the bottom, where the newest one always is.
        className={cn("h-full overflow-y-auto overflow-x-hidden", callScreen && "flex flex-col")}
        // overflow-x-hidden alone does not stop sideways scrolling: a hidden
        // axis is still scrollable by everything but the wheel — scrollIntoView,
        // focus, a drag-select, find-in-page, a touch pan on iOS. So a row too
        // wide for the transcript left the whole conversation parked to the
        // right, with no scrollbar to get back. The guard that holds is the
        // overflow-x-clip on the virtual container below: clipped overflow is
        // not scrollable overflow, so this element's horizontal scroll range is
        // always zero. A wide row must still wrap or scroll inside itself;
        // e2e/chat-width.spec.ts checks every row's geometry for that.
        //
        // "contain": the end-of-list bounce stays (it is macOS's native
        // rubber-band; its length is set by the OS, not here), but a scroll
        // past either end never chains to the page behind the transcript.
        //
        // The scroll paddings keep the browser's own scrolling (focus moving
        // into a row, keyboard paging) from parking content under floating
        // chrome; the virtualizer reserves the same insets as content padding.
        style={{
          overscrollBehavior: "contain",
          scrollPaddingTop: "var(--chat-top-inset, 0px)",
          scrollPaddingBottom: "var(--chat-bottom-inset, 0px)",
        }}
        // Focus target for "focus the conversation" — makes the transcript
        // keyboard-scrollable (arrows, PageUp/Down, Home/End) without stealing
        // those keys from anywhere else, since they only apply while focused.
        data-context="transcript"
        tabIndex={-1}
      >
        {/* The virtual space: as tall as every row measured or estimated,
            with only the rows near the viewport actually rendered. */}
        {/* Height is written by the virtualizer (directDomUpdates), not JSX.
            overflow-x-clip, not hidden: clip makes no scroll container, so the
            y axis stays visible and the rows' sticky toolbars still stick to
            the scroller, while nothing a row pushes past the column edge can
            give the scroller a horizontal range (see the scroller above). */}
        <div ref={virtualizer.containerRef} className={cn("relative w-full overflow-x-clip", callScreen && "mt-auto shrink-0")}>
          {/* The space paddingStart reserves above row 0: the manual
              "load more" affordance, or the start-of-history marker. Fixed
              height in every state, so it never moves the rows below it.
              The in-flight indicator is the viewport overlay further down:
              this band is usually scrolled out of sight when a load starts. */}
          <div
            className="absolute inset-x-0 flex items-center justify-center gap-2 text-xs text-muted-foreground"
            style={{ top: chromeInsets.top, height: TIMELINE_HEADER_PX }}
          >
            {onLoadOlderMessages && hasOlderMessages && !isLoadingOlderMessages && (
              <button
                type="button"
                onClick={userLoadOlder}
                className="rounded-full px-3 py-1 transition-colors hover:text-foreground focus-visible:text-foreground"
              >
                Load earlier messages
              </button>
            )}
            {onLoadOlderMessages && !hasOlderMessages && !isLoadingOlderMessages && !callScreen && timelineItems.length > 0 && (
              <span data-testid="start-of-conversation">Start of conversation</span>
            )}
          </div>
          {virtualizer
            .getVirtualItems()
            .map((virtualRow) => renderRow(virtualRow.index, timelineItems[virtualRow.index]))}
          {/* The footer sits in the paddingEnd the virtualizer reserves for
              it, so "the end" it pins to includes the footer. Anchored to the
              container's bottom edge, which the virtualizer sizes directly,
              so it moves with the total without a re-render — lifted above
              the floating composer band's share of that padding. */}
          <div ref={timeline.footerRef} className="absolute inset-x-0" style={{ bottom: chromeInsets.bottom }}>
            {footer ? (
              <div className={cn(COLUMN_CLASS, "pb-6")}>
                <LiveTurnFoldContext.Provider value={liveWorkIndex >= 0}>{footer}</LiveTurnFoldContext.Provider>
              </div>
            ) : (
              <div className="pb-6" />
            )}
          </div>
        </div>
      </div>
    </div>
  );
});
