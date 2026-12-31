import { isLegacySpawnCompletion } from "@reliantlabs/app-core/legacy-activity";
import { isSpawnTool } from "@reliantlabs/app-core/spawn-tool";
import type { ChatState } from "@reliantlabs/sdk/client";

import {
  AgentMessageKind,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  ToolCallStatus,
} from "../gen/reliant/v1/chat_pb";
import { transcriptKind } from "./transcript-visibility";

type Message = ChatState["messages"][number];
export type TranscriptMessage = Message & {
  continuation?: boolean;
  surfacedSpawn?: boolean;
  surfacedQuestion?: boolean;
  surfacedWait?: boolean;
};

/** The default simplified transcript keeps sibling/inherited history, not spawn bodies. */
export function transcriptMessages(state: ChatState, includeQuestions = false): TranscriptMessage[] {
  const saved = new Set(state.messages.map(({ id }) => id));
  const spawned = new Set(
    state.threads
      .filter((thread) => thread.chat_id === state.chatId && thread.origin === "spawn")
      .flatMap((thread) => [thread.thread, thread.workflow_id].filter(Boolean)),
  );
  const messages = [...state.messages, ...Object.values(state.streaming).filter(({ id }) => !saved.has(id))];
  const counts = new Map<string, number>();
  for (const message of messages) for (const block of message.contentBlocks) {
    if (block.type === ContentBlockType.TOOL_CALL && block.toolCallId)
      counts.set(block.toolCallId, (counts.get(block.toolCallId) ?? 0) + 1);
  }
  const isWait = (block: Message["contentBlocks"][number]) =>
    block.toolName === "wait_for" && !!block.toolCallId &&
    counts.get(block.toolCallId) === 1 && !state.toolResults[block.toolCallId]?.is_error &&
    block.toolCallStatus !== ToolCallStatus.FAILED && block.toolCallStatus !== ToolCallStatus.CANCELLED &&
    !["failed", "denied", "cancelled"].includes(state.toolCalls.get(block.toolCallId)?.status ?? "");
  return messages
    .filter((message) => !spawned.has(message.thread))
    .flatMap((message) => splitAroundTools(message, includeQuestions, isWait));
}

/** Match web's prose / Activity / prose without adding or rewriting SDK state. */
function splitAroundTools(message: Message, includeQuestions: boolean, isWait: (block: Message["contentBlocks"][number]) => boolean): TranscriptMessage[] {
  if (message.role !== MessageRole.ASSISTANT || transcriptKind(message) !== "message")
    return [message];
  const { contentBlocks } = message;
  const hasSurfaced = contentBlocks.some(
    (block) =>
      block.type === ContentBlockType.TOOL_CALL &&
      !!block.toolCallId &&
      (isSpawnTool(block.toolName || "") || isWait(block) || (includeQuestions && block.toolName === "ask_user")),
  );
  const hasCalls = contentBlocks.some(
    ({ type, toolCallId }) => type === ContentBlockType.TOOL_CALL && toolCallId,
  );
  const hasText = contentBlocks.some(
    ({ type, content }) => type === ContentBlockType.TEXT && content?.trim(),
  );
  if (!hasCalls || (!hasText && !hasSurfaced)) return [message];

  const slices: {
    kind: "work" | "spawn" | "question" | "wait" | "text";
    first: number;
    blocks: Message["contentBlocks"];
  }[] = [];
  contentBlocks.forEach((block, index) => {
    const work = block.type === ContentBlockType.TOOL_CALL && !!block.toolCallId;
    const prose = block.type === ContentBlockType.TEXT && !!block.content?.trim();
    if (!work && !prose) return;
    const kind = work
      ? isSpawnTool(block.toolName || "")
        ? "spawn"
        : isWait(block)
          ? "wait"
          : includeQuestions && block.toolName === "ask_user"
            ? "question"
            : "work"
      : "text";
    const last = slices.at(-1);
    if (last?.kind === kind && kind !== "spawn" && kind !== "question" && kind !== "wait") last.blocks.push(block);
    else slices.push({ kind, first: index, blocks: [block] });
  });
  let firstProse = true;
  let lastProse = slices.length - 1;
  while (lastProse >= 0 && slices[lastProse].kind !== "text") lastProse--;
  const attachmentSlice = lastProse >= 0 ? lastProse : slices.length - 1;
  return slices.map((slice, index) => {
    // Keep the existing text row key when tools arrive in a streaming message.
    const id =
      slice.kind === "text" && firstProse
        ? message.id
        : `${message.id}:${slice.kind}:${slice.first}`;
    if (slice.kind === "text") firstProse = false;
    return {
      ...message,
      id,
      contentBlocks: slice.blocks,
      surfacedSpawn: slice.kind === "spawn",
      surfacedQuestion: slice.kind === "question",
      surfacedWait: slice.kind === "wait",
      continuation: index !== lastProse,
      attachments: index === attachmentSlice ? message.attachments : [],
    };
  });
}

/** Web folds routine agent reports beside work, not warnings, failures or media. */
export function isRoutineAgentMail(message: Message): boolean {
  if (
    message.displayStyle === DisplayStyle.WARNING ||
    message.displayStyle === DisplayStyle.HIDDEN ||
    message.attachments.length > 0
  )
    return false;
  if (message.sender?.threadId) {
    return ![
      AgentMessageKind.FAILED,
      AgentMessageKind.CANCELLED,
      AgentMessageKind.WAIT_RESULT,
    ].includes(message.sender.kind);
  }
  const [block] = message.contentBlocks;
  return (
    message.role === MessageRole.SYSTEM &&
    message.displayStyle === DisplayStyle.INFO &&
    message.contentBlocks.length === 1 &&
    block?.type === ContentBlockType.TEXT &&
    isLegacySpawnCompletion(block.content ?? "")
  );
}
