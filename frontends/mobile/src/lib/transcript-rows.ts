import { surfacedKind, type SurfacedKind } from "@reliantlabs/app-core/surfaced-tools";
import { transcriptEntries } from "@reliantlabs/app-core/transcript-entries";
import { messageKind } from "@reliantlabs/app-core/transcript-message";
import { mobileTranscriptPolicy } from "@reliantlabs/app-core/transcript-policy";
import { contentSegments } from "@reliantlabs/app-core/transcript-segments";
import { buildTranscriptTimeline, createFoldKeys, type FoldKeys, type TimelineSegment } from "@reliantlabs/app-core/transcript-timeline";
import type { ChatState } from "@reliantlabs/sdk/client";

import { ContentBlockType, ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import { createWorkProjection, durableToolStatus, heldMessages, toolCallOwners, type TurnWork } from "./turn-work";

type Message = ChatState["messages"][number];
type Block = Message["contentBlocks"][number];

/** The parts of a chat's state its rows are made of. */
export type TranscriptState = Pick<
  ChatState,
  | "chatId"
  | "messages"
  | "streaming"
  | "threads"
  | "toolCalls"
  | "toolResults"
  | "workflowStatus"
  | "pendingQuestions"
  | "asyncQuestions"
>;

/** One row of the native transcript: a slice of a message, or a fold of work. */
export type TranscriptMessage = Message & {
  body: string;
  kind: "message" | "notice" | "compaction";
  /** The message this row is from. `id` can be a slice's or a fold's key instead. */
  messageId: string;
  /** All the message says, on the row that carries its time; else empty. */
  prose: string;
  /** An earlier slice of a message: its time and attachments are on a later row. */
  continuation: boolean;
  surfaced?: SurfacedKind;
  surfacedSpawn: boolean;
  surfacedQuestion: boolean;
  surfacedWait: boolean;
  work?: TurnWork;
};

type Execution = { call: { id: string; name: string }; block: Block };
const segmentCache = new WeakMap<Message, readonly NativeSegment[]>();
type NativeSegment = TimelineSegment<Execution> & { blocks?: Block[] };

function segmentsOf(message: Message): readonly NativeSegment[] {
  let segments = segmentCache.get(message);
  if (!segments) {
    segments = contentSegments(message.contentBlocks).map((segment): NativeSegment =>
      segment.kind === "tools"
        ? { kind: "tools", executions: segment.calls.map(({ id, name, block }) => ({ call: { id, name }, block })) }
        : segment,
    );
    segmentCache.set(message, segments);
  }
  return segments;
}

const textOf = (segments: readonly NativeSegment[]) =>
  segments.flatMap((segment) => (segment.kind === "text" && segment.text.trim() ? [segment.text] : [])).join("\n\n");

export interface TranscriptOptions {
  /** This person may read tool arguments: never a shared viewer or an unverified chat. */
  ownerDetails?: boolean;
  /** A shared chat: no work folds. */
  viewer?: boolean;
  /** Fold keys from earlier builds, so a fold keeps its row as history arrives. */
  foldKeys?: FoldKeys;
  /** One sub-agent's transcript instead of the chat's. */
  thread?: string;
}

/**
 * The native transcript: which messages are listed, how runs of work fold and
 * which calls stay on screen are the rules web runs (app-core), under the
 * native policy.
 */
export function transcriptRows(
  state: TranscriptState,
  { ownerDetails = false, viewer = false, foldKeys = createFoldKeys(), thread: only }: TranscriptOptions = {},
): TranscriptMessage[] {
  const policy = mobileTranscriptPolicy({ ownerDetails: ownerDetails && !viewer, viewer });
  const messages = heldMessages(state);
  const spawned = new Set(
    state.threads
      .filter((thread) => thread.chat_id === state.chatId && thread.origin === "spawn" && thread.thread !== only)
      .flatMap((thread) => [thread.thread, thread.workflow_id].filter(Boolean)),
  );
  // Root threads have three spellings; folds must see one.
  const threadKey = (thread: string) => (thread === "0" ? state.chatId : thread);
  const entries = transcriptEntries(messages, {
    chatId: state.chatId,
    policy,
    threadOf: (thread) => (spawned.has(thread) ? { isMain: false, isSpawn: true } : undefined),
    collapseSpawns: true,
    isVisible: only ? (thread) => thread === only : undefined,
    message: (message: Message, thread) => ({ type: "message" as const, message, workflow: { thread: threadKey(thread) } }),
  });

  const owners = toolCallOwners(messages);
  const isSurfaced = ({ call, block }: Execution) => {
    const id = block.toolCallId;
    if (!id) return null;
    const refused = block.toolCallStatus === ToolCallStatus.FAILED || block.toolCallStatus === ToolCallStatus.CANCELLED;
    return surfacedKind(
      {
        call,
        // The result index is chat-wide: never read a reused id through it.
        result: owners.get(id)?.count === 1 ? state.toolResults[id] : undefined,
        status: refused ? durableToolStatus(block) : state.toolCalls.get(id)?.status,
        ambiguous: owners.get(id)?.count !== 1,
      },
      policy.surfaced,
    );
  };

  const timeline = buildTranscriptTimeline(entries, {
    policy,
    segmentsOf,
    workflowOf: (item) => item.workflow,
    isSurfaced: (execution: Execution) => isSurfaced(execution) !== null,
    foldKeys,
  });

  const project = createWorkProjection(state, ownerDetails && !viewer);
  const row = (message: Message, over: Partial<TranscriptMessage>): TranscriptMessage => ({
    ...message,
    messageId: message.id,
    body: "",
    prose: "",
    kind: "message",
    continuation: false,
    surfacedSpawn: false,
    surfacedQuestion: false,
    surfacedWait: false,
    ...over,
  });

  return timeline.flatMap((item): TranscriptMessage[] => {
    if (item.type === "work") {
      const { work } = item;
      const partCalls = work.parts.map(({ message, segmentIndexes, callIds }) => {
        const segments = segmentsOf(message);
        return segmentIndexes.flatMap((index) => {
          const segment = segments[index];
          if (segment?.kind !== "tools") return [];
          return segment.executions.filter(({ call }) => !callIds || callIds.includes(call.id)).map(({ block }) => block);
        });
      });
      const first = work.events?.[0]?.message ?? work.parts[0].message;
      return [row(first, {
        id: work.key,
        attachments: [],
        contentBlocks: partCalls.flat(),
        work: project(work, partCalls),
      })];
    }
    const { message, slice } = item;
    const key = item.key ?? message.id;
    const segments = segmentsOf(message);
    if (slice?.role === "surfaced") {
      const segment = segments[slice.segmentIndexes[0]];
      const execution = segment?.kind === "tools"
        ? segment.executions.find(({ call }) => call.id === slice.callIds?.[0])
        : undefined;
      if (!execution) return [];
      const surfaced = isSurfaced(execution) ?? undefined;
      return [row(message, {
        id: key,
        attachments: [],
        contentBlocks: [execution.block],
        continuation: true,
        surfaced,
        surfacedSpawn: surfaced === "spawn",
        surfacedQuestion: surfaced === "question",
        surfacedWait: surfaced === "wait",
      })];
    }
    const shown = slice ? slice.segmentIndexes.map((index) => segments[index]) : segments;
    const kind = messageKind(message);
    if (kind === "hidden") return [];
    const chrome = !slice || !!slice.chrome;
    return [row(message, {
      id: key,
      kind,
      body: textOf(shown),
      prose: chrome ? textOf(segments) : "",
      attachments: chrome ? message.attachments : [],
      contentBlocks: slice
        ? shown.flatMap((segment) => segment.blocks ?? [])
        : message.contentBlocks.filter(({ type }) => type === ContentBlockType.TEXT),
      continuation: !chrome,
    })];
  });
}
