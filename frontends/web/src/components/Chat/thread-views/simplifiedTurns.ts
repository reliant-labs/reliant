/**
 * Simplified chat thread, as web draws it: the shared folded-transcript pass
 * (@reliantlabs/app-core/transcript-timeline) bound to web's messages, segment
 * reader and transcript policy. The rules live there; native runs the same
 * ones.
 */

import {
  buildTranscriptTimeline,
  type FoldKeys,
  type SimplifiableItem as CoreSimplifiableItem,
  type SlicedMessageItem,
  type TurnWork as CoreTurnWork,
  type WorkItem as CoreWorkItem,
} from "@reliantlabs/app-core/transcript-timeline";
import { WEB_TRANSCRIPT_POLICY } from "@reliantlabs/app-core/transcript-policy";
import type { Message } from "../../../gen/reliant/v1/chat_pb";
import { getProcessedMessage } from "../../../lib/messageProcessor";
import type { MessageSegment, ToolExecution, ToolResultsByCallId } from "../../../lib/messageProcessor";
import type { Approval } from "../../../gen/reliant/v1/approval_pb";

export { createFoldKeys, liveFoldIndex } from "@reliantlabs/app-core/transcript-timeline";
export type { FoldKeys, MessageSlice, MessageSliceRole, SlicedMessageItem } from "@reliantlabs/app-core/transcript-timeline";
export { isFoldableActivityMessage, isRoutineActivityMessage } from "@reliantlabs/app-core/transcript-message";
export { isSurfacedMediaTool } from "@reliantlabs/app-core/surfaced-tools";

export type TurnWork = CoreTurnWork<Message>;
export type WorkItem<W> = CoreWorkItem<W, Message>;
export type SimplifiableItem = CoreSimplifiableItem<Message>;

/**
 * Whether a tool call stays on screen as its own row, at its place, rather
 * than inside a fold. Given the call as the segments carry it; a caller that
 * judges by result or approval joins those in itself.
 */
export type SurfacedExecutionPredicate = (execution: ToolExecution) => boolean;

/** Reads a message's ordered segments (callers pass a memoized reader). */
export type SegmentReader = (message: Message) => readonly MessageSegment[];

// Segment kinds depend only on the message, never on results/approvals, so the
// reader passes the same constant empties every time: getProcessedMessage's
// WeakMap memo is keyed on those refs, and fresh `{}`/`[]` per call would miss.
const EMPTY_RESULTS: ToolResultsByCallId = {};
const EMPTY_APPROVALS: Approval[] = [];

/** A SegmentReader backed by getProcessedMessage's per-message memo. */
export function createSegmentReader(): SegmentReader {
  return (message) => getProcessedMessage(message, EMPTY_RESULTS, EMPTY_APPROVALS).segments;
}

export function buildSimplifiedTimeline<I extends SimplifiableItem, W>(
  items: readonly I[],
  opts: {
    segmentsOf: SegmentReader;
    workflowOf: (item: I & { type: "message" }) => W;
    /**
     * A tool call that stays on screen as its own row (see
     * SurfacedExecutionPredicate). Default: none.
     */
    isSurfaced?: SurfacedExecutionPredicate;
    /** Fold keys from earlier builds of this timeline; omitted, none carry over. */
    foldKeys?: FoldKeys;
  },
): Array<SlicedMessageItem<I> | WorkItem<W>> {
  return buildTranscriptTimeline<Message, ToolExecution, I, W>(items, { ...opts, policy: WEB_TRANSCRIPT_POLICY });
}
