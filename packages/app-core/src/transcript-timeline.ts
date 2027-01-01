/**
 * The folded transcript: the presentation-only pass that folds runs of
 * non-text work into single rows. Web and native run this same pass; what
 * they do differently is in their TranscriptPolicy (transcript-policy.ts).
 *
 * It is the detailed transcript with every maximal run of work — tool calls,
 * and the routine agent mail that arrives between them — folded into one
 * "Activity" row. Assistant prose is never folded: it is the agent talking to
 * the user. So a message [text, tools, text] renders as prose / fold / prose,
 * and a turn of many LLM calls reads as its narration with a fold wherever the
 * agent went quiet and worked.
 *
 * The model's thinking (a `thinking` segment) is a quiet "Thought" row, and
 * goes with what it led to. Thinking that leads into tool calls (the next
 * thing the message says is a tool call), or that trails an open run of them,
 * is part of the work: a row inside the fold, so a turn that thinks between
 * every call still reads as one fold. Thinking that leads into prose stays
 * on screen, just above that prose.
 *
 * A tool call the user must see (surfaced-tools.ts) is a boundary just like
 * prose: [tool, ask_user, tool] renders as fold / card / fold. Nothing that
 * stays on screen is ever collected under a fold's header, away from where it
 * happened.
 *
 * It never clones or mutates a message. A row names a message plus the indexes
 * of the segments it renders (a MessageSlice).
 */

import { isFoldableActivityMessage, MESSAGE_ROLE, type TranscriptSource } from "./transcript-message";
import type { TranscriptPolicy } from "./transcript-policy";

/**
 * How a sliced message renders the segments it was given.
 *
 * - `prose`: assistant text, as a message row. With `chrome` it also carries
 *   the message's timestamp, actions and attachments — set on a message's LAST
 *   prose slice only, so a message cut in three shows them once.
 * - `work`: a part of a fold's expanded body — tool rows and their media,
 *   without the message chrome.
 * - `surfaced`: tool calls that stay on screen as a row of their own (see
 *   surfaced-tools.ts), without the message chrome.
 */
export type MessageSliceRole = "prose" | "work" | "surfaced";

/** Which of a message's segments a row renders, and how. */
export interface MessageSlice {
  /** Indexes into the segments the reader returns for the message, ascending. */
  segmentIndexes: readonly number[];
  role: MessageSliceRole;
  /** `prose` only: this row carries the message's chrome. */
  chrome?: boolean;
  /**
   * The tool calls (by call id) the row renders of its tools segments, when
   * not all of them: a surfaced call cuts its segment into fold / call / fold.
   * Absent: every call of every listed segment.
   */
  callIds?: readonly string[];
  /**
   * `work` only: this slice is its fold's only row and holds no read-only
   * call, so its calls render as rows of their own, never wrapped in one
   * group row: the fold is already that group.
   */
  ungrouped?: boolean;
}

/** What the pass reads of a segment. */
export type TimelineSegment<E> =
  | { kind: "text"; text: string }
  | { kind: "thinking" }
  | { kind: "tools"; executions: readonly E[] };

/** One folded run of work: tool segments and the agent mail between them. */
export interface TurnWork<M> {
  /**
   * Named on first render for where the run opened: `work-<message id>-<segment
   * index>` of its first tool segment (`…:<call id>` when the run opens after a
   * surfaced call of that segment), or `work-<message id>` when it opens on
   * mail. Then kept for as long as the run holds any call or mail it held
   * before (see FoldKeys), whichever edge moves. The virtualizer re-finds the
   * reader's row by key: a fold whose key changed as messages arrived would
   * remount and jump the scroll, and one renamed by a scroll-back page is not
   * compensated at all.
   */
  key: string;
  thread: string;
  /**
   * The run's tool work, in render order; each entry is one message's slice.
   * `callIds` as in MessageSlice: set when a surfaced call cut a segment.
   */
  parts: ReadonlyArray<{ message: M; segmentIndexes: readonly number[]; callIds?: readonly string[] }>;
  /** Agent mail and routine notices, retained in full in the expanded body.
   * afterPart is the number of parts preceding the message (0 means before all).
   * The original message supplies its timestamp and navigation metadata.
   */
  events?: ReadonlyArray<{ type: "message"; message: M; afterPart: number }>;
}

/** The subset of a timeline item this pass reads. */
export type SimplifiableItem<M> =
  | { type: "message"; message: M; workflow: { thread: string } }
  | { type: Exclude<string, "message"> };

/**
 * A message row, annotated with the slice it renders. `key` is set when the
 * row is not the message's first: a message can now yield several rows, and
 * each needs a row key of its own.
 */
export type SlicedMessageItem<T> = T & { slice?: MessageSlice; key?: string };

/** The fold row inserted for a run of work. */
export interface WorkItem<W, M> {
  type: "work";
  work: TurnWork<M>;
  workflow: W;
}

/**
 * The key each piece of folded work was last rendered under, kept across
 * rebuilds: a tool call by `<message id>:<call id>`, a mail message by its id.
 * Per call, not per message: one message can feed several folds.
 *
 * Neither edge of a run is a stable name for it. Streaming moves its end, and
 * a scroll-back page moves its START: the page boundary usually cuts the run at
 * the top in half, so the older page brings the run's earlier calls and the
 * fold named for its first loaded call would be renamed for an older one. That
 * fold is the row at the top of the viewport when the page lands — the row the
 * virtualizer re-finds by key to hold the reader in place. Renamed, it is not
 * found, the prepend is not compensated, the reader stays at scrollTop 0, and
 * the next page loads; then the next, until the whole history has loaded with
 * the reader pinned to the top.
 *
 * So a fold inherits the key of any call or mail it already held, and only a
 * fold of entirely new work is named afresh. Create one per timeline.
 */
export type FoldKeys = Map<string, string>;

export function createFoldKeys(): FoldKeys {
  return new Map();
}

const NO_INDEXES: readonly number[] = [];

type AnySegment = TimelineSegment<unknown>;

function isBlankText(segment: AnySegment): boolean {
  return segment.kind === "text" && segment.text.trim() === "";
}

function isThinking(segment: AnySegment): boolean {
  return segment.kind === "thinking";
}

/**
 * What the thinking at `s` leads into: the kind of the next segment that is
 * neither thinking nor blank text, or null when the message ends first.
 */
function nextSaid(segments: readonly AnySegment[], s: number): "tools" | "text" | null {
  for (let t = s + 1; t < segments.length; t++) {
    const segment = segments[t];
    if (isThinking(segment) || isBlankText(segment)) continue;
    return segment.kind === "tools" ? "tools" : "text";
  }
  return null;
}

/**
 * Rewrites `items` for the folded transcript in one linear pass. Rows the pass
 * does not change (non-message items, text-only messages, boundaries) are
 * returned as the same objects.
 *
 * A work run is a maximal sequence, on one thread, of tool calls, blank
 * text, the thinking that leads into or trails those calls, and foldable
 * activity messages. Non-blank assistant text, a surfaced
 * tool call, a human message, errors, info, run outputs, thread changes,
 * warnings and anything else closes it. A run becomes a fold when it ran a tool or holds at least
 * two activity messages; a lone message with no tool work stays its own row.
 *
 * `items` come from transcriptEntries (transcript-entries.ts), which has
 * already left out what no transcript lists.
 */
export function buildTranscriptTimeline<
  M extends TranscriptSource,
  E extends { call: { id: string } },
  I extends SimplifiableItem<M>,
  W,
>(
  items: readonly I[],
  opts: {
    policy: TranscriptPolicy;
    segmentsOf: (message: M) => readonly TimelineSegment<E>[];
    workflowOf: (item: I & { type: "message" }) => W;
    /**
     * A tool call that stays on screen as its own row (surfaced-tools.ts).
     * Default: none.
     */
    isSurfaced?: (execution: E) => boolean;
    /** Fold keys from earlier builds of this timeline; omitted, none carry over. */
    foldKeys?: FoldKeys;
  },
): Array<SlicedMessageItem<I> | WorkItem<W, M>> {
  const { policy, segmentsOf, workflowOf, isSurfaced = () => false, foldKeys = createFoldKeys() } = opts;
  // Reasoning the client does not draw says nothing, like a blank line.
  const thoughts = policy.thinking === "row";
  const saysNothing = (segment: AnySegment) => isBlankText(segment) || (!thoughts && isThinking(segment));
  const out: Array<SlicedMessageItem<I> | WorkItem<W, M>> = [];
  // Keys already given out in this build. A run that split in two (an error
  // spliced in mid-run) has two folds remembering one key; only the first
  // keeps it, because two rows sharing a key breaks the virtualizer.
  const usedKeys = new Set<string>();

  type Part = {
    message: M;
    segments: readonly TimelineSegment<E>[];
    segmentIndexes: number[];
    callIds: string[];
  };
  type Event = { type: "message"; message: M; afterPart: number };
  type Run = {
    /** The key the run is named if none of its work was rendered before. */
    fresh: string;
    thread: string;
    workflow: W;
    parts: Part[];
    events: Event[];
    eventItems: I[];
    tools: number;
    /** FoldKeys ids of the run's calls and mail, in render order. */
    members: string[];
  };
  // The open run. Nothing is pushed to `out` while it is open — whatever would
  // be closes it first — so the run's row is pushed, in place, on close.
  // (Cast, not annotated: the helpers below reassign it, which TypeScript's
  // narrowing-by-assignment would not see.)
  let run = null as Run | null;

  // The first remembered key of the run's work that this build has not given
  // out yet; else its fresh key, suffixed if a remembered one took it. Then
  // every member remembers the key it was rendered under.
  const keyOf = (r: Run): string => {
    let key = r.members.map((m) => foldKeys.get(m)).find((k) => k !== undefined && !usedKeys.has(k));
    if (key === undefined) {
      key = r.fresh;
      for (let n = 2; usedKeys.has(key); n++) key = `${r.fresh}~${n}`;
    }
    usedKeys.add(key);
    for (const m of r.members) foldKeys.set(m, key);
    return key;
  };

  const close = () => {
    if (!run) return;
    const r = run;
    run = null;
    if (policy.folds && (r.tools > 0 || r.events.length >= 2)) {
      out.push({
        type: "work",
        work: {
          key: keyOf(r),
          thread: r.thread,
          parts: r.parts.map(toTurnWorkPart),
          ...(r.events.length ? { events: r.events } : {}),
        },
        workflow: r.workflow,
      });
      return;
    }
    // Not worth a fold: the lone message keeps its own row. Any parts are
    // blank text, which renders nothing. (A client that draws no folds keeps
    // each activity message as a row, and the work as nothing.)
    for (const item of r.eventItems) out.push(item);
  };

  const open = (fresh: string, thread: string, item: I & { type: "message" }): Run => {
    const opened: Run = {
      fresh,
      thread,
      workflow: workflowOf(item),
      parts: [],
      events: [],
      eventItems: [],
      tools: 0,
      members: [],
    };
    run = opened;
    return opened;
  };

  // A part names whole segments, plus the calls it holds when a surfaced call
  // cut one of its tools segments.
  const toTurnWorkPart = ({ message, segments, segmentIndexes, callIds }: Part): TurnWork<M>["parts"][number] => {
    const held = new Set(callIds);
    const partial = segmentIndexes.some((s) => {
      const segment = segments[s];
      return segment.kind === "tools" && segment.executions.some((execution) => !held.has(execution.call.id));
    });
    return partial ? { message, segmentIndexes, callIds } : { message, segmentIndexes };
  };

  /** Adds segment `s` of `message` to the open run: one call of it, or blank text. */
  const addWork = (message: M, segments: readonly TimelineSegment<E>[], s: number, callId?: string) => {
    if (!run) return;
    let last = run.parts[run.parts.length - 1];
    // A message's work segments are contiguous within a run (its prose or a
    // surfaced call would have closed the run), so the last part is this
    // message's if any is.
    if (last?.message !== message) {
      last = { message, segments, segmentIndexes: [], callIds: [] };
      run.parts.push(last);
    }
    if (last.segmentIndexes[last.segmentIndexes.length - 1] !== s) last.segmentIndexes.push(s);
    if (callId !== undefined) {
      last.callIds.push(callId);
      run.members.push(`${message.id}:${callId}`);
      run.tools += 1;
    }
  };

  // The latest surfaced-call row. Adjacent surfaced calls of one tools
  // segment share it while it is still the last row out.
  let surfaced = null as { row: SlicedMessageItem<I>; message: M; s: number; callIds: string[] } | null;

  for (const item of items) {
    if (item.type !== "message") {
      if (!policy.inlineEvents) continue;
      close();
      out.push(item);
      continue;
    }
    const messageItem = item as I & { type: "message"; message: M; workflow: { thread: string } };
    const { message } = messageItem;
    const thread = messageItem.workflow.thread;

    if (isFoldableActivityMessage(message)) {
      // The timeline workflow can be an aggregate parent while the message
      // still names a different thread; never fold that cross-thread notice.
      // "0" is how old rows name the main thread.
      if (!message.thread || message.thread === "0" || message.thread === thread) {
        if (run && run.thread !== thread) close();
        const r = run ?? open(policy.loneReportKeepsKey ? message.id : `work-${message.id}`, thread, messageItem);
        r.events.push({ type: "message", message, afterPart: r.parts.length });
        r.eventItems.push(item);
        r.members.push(message.id);
        continue;
      }
      close();
      out.push(item);
      continue;
    }

    if (message.role !== MESSAGE_ROLE.ASSISTANT || message.displayStyle) {
      close();
      out.push(item);
      continue;
    }

    const segments = segmentsOf(message);
    const hasAttachments = (message.attachments?.length ?? 0) > 0;

    if (!segments.some((segment) => segment.kind === "tools")) {
      // A blank assistant message (an LLM call that has not said anything
      // yet) joins the open run, so a live fold stays the last row between
      // calls; so does one that has only thought so far, after a run of tool
      // calls. Anything else here is prose: the whole message, as detailed.
      const joins =
        run !== null &&
        run.thread === thread &&
        !hasAttachments &&
        segments.every((segment) => isBlankText(segment) || isThinking(segment)) &&
        (run.tools > 0 || segments.every(saysNothing));
      if (joins) {
        segments.forEach((_, s) => addWork(message, segments, s));
        continue;
      }
      // With no thought rows a message that only thought draws nothing, so it
      // must not split the work around it.
      if (!thoughts && !hasAttachments && segments.every(saysNothing)) continue;
      close();
      out.push(item);
      continue;
    }

    // A message with tool work: cut it into prose slices, work, and the
    // surfaced calls' rows, each at its place.
    //
    // Row keys count segments. Where no thought row is drawn they skip the
    // thinking ones: a streaming reply carries none and its saved message
    // does, and that must not rename (and remount) the rows after it.
    const at = (s: number) => thoughts ? s : s - segments.slice(0, s).filter(isThinking).length;
    type ProseSlice = { segmentIndexes: number[]; role: "prose"; chrome?: boolean };
    let prose = null as ProseSlice | null;
    let lastProse = null as ProseSlice | null;
    const pushProse = (slice: ProseSlice, s: number) => {
      // The message's first row keeps its plain key, so a text-only
      // message that starts calling tools mid-stream keeps its row.
      out.push(lastProse
        ? { ...item, slice, key: `${message.id}:${at(s)}` }
        : { ...item, slice });
      lastProse = slice;
    };
    // Thinking that leads into tool calls, waiting for the run they open.
    let thinking: number[] = [];
    // Leading into a surfaced call (or nothing), it is not work after all:
    // it stays on screen, where it was.
    const thinkingStays = () => {
      if (thinking.length === 0) return;
      pushProse({ segmentIndexes: thinking, role: "prose" }, thinking[0]);
      thinking = [];
    };
    for (let s = 0; s < segments.length; s++) {
      const segment = segments[s];
      if (thoughts && isThinking(segment)) {
        const next = nextSaid(segments, s);
        const openRun = run !== null && run.thread === thread ? run : null;
        if (next === "tools" || (next === null && openRun !== null && openRun.tools > 0)) {
          prose = null;
          if (openRun) addWork(message, segments, s);
          else thinking.push(s);
          continue;
        }
      }
      if (segment.kind === "tools") {
        prose = null;
        segment.executions.forEach((execution, e) => {
          const callId = execution.call.id;
          if (isSurfaced(execution)) {
            // A boundary, like prose: the run before it folds on its own.
            close();
            thinkingStays();
            if (policy.joinSurfacedCalls && surfaced && surfaced.message === message && surfaced.s === s && out[out.length - 1] === surfaced.row) {
              surfaced.callIds.push(callId);
              return;
            }
            const callIds = [callId];
            const row: SlicedMessageItem<I> = {
              ...item,
              slice: { segmentIndexes: [s], role: "surfaced", callIds },
              key: `${message.id}:${at(s)}:${callId}`,
            };
            out.push(row);
            surfaced = { row, message, s, callIds };
            return;
          }
          if (run && run.thread !== thread) close();
          // A run opening mid-segment (after a surfaced call) names the call,
          // so the folds either side of that call keep distinct keys.
          if (!run) open(e === 0 ? `work-${message.id}-${at(s)}` : `work-${message.id}-${at(s)}:${callId}`, thread, messageItem);
          for (const t of thinking) addWork(message, segments, t);
          thinking = [];
          addWork(message, segments, s, callId);
        });
      } else if (saysNothing(segment)) {
        if (prose) prose.segmentIndexes.push(s);
        else if (run && run.thread === thread) addWork(message, segments, s);
        // Otherwise there is nothing to attach it to, and it renders nothing.
      } else if (prose) {
        prose.segmentIndexes.push(s);
      } else {
        close();
        prose = { segmentIndexes: [s], role: "prose" };
        pushProse(prose, s);
      }
    }
    thinkingStays();
    if (lastProse) {
      lastProse.chrome = true;
    } else if (hasAttachments) {
      // Attachments live on the message chrome; keep them visible.
      close();
      out.push({ ...item, slice: { segmentIndexes: NO_INDEXES, role: "prose", chrome: true } });
    }
  }
  close();
  return out;
}

/** The row of the fold still being worked on: the last one, while the run goes on. */
export function liveFoldIndex<R>(rows: readonly R[], running: boolean, isFold: (row: R) => boolean): number {
  const last = rows.length - 1;
  return running && last >= 0 && isFold(rows[last]) ? last : -1;
}
