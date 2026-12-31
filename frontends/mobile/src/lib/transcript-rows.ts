import { isLegacySpawnCompletion } from "@reliantlabs/app-core/legacy-activity";
import { isSpawnTool } from "@reliantlabs/app-core/spawn-tool";
import type { ChatState } from "@reliantlabs/sdk/client";

import {
  AgentMessageKind,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
} from "../gen/reliant/v1/chat_pb";
import { transcriptKind } from "./transcript-visibility";

type Message = ChatState["messages"][number];
export type TranscriptMessage = Message & { continuation?: boolean; surfacedSpawn?: boolean };

/** The default simplified transcript keeps sibling/inherited history, not spawn bodies. */
export function transcriptMessages(state: ChatState): TranscriptMessage[] {
  const saved = new Set(state.messages.map(({ id }) => id));
  const spawned = new Set(
    state.threads
      .filter((thread) => thread.chat_id === state.chatId && thread.origin === "spawn")
      .flatMap((thread) => [thread.thread, thread.workflow_id].filter(Boolean)),
  );
  return [...state.messages, ...Object.values(state.streaming).filter(({ id }) => !saved.has(id))]
    .filter((message) => !spawned.has(message.thread))
    .flatMap(splitAroundTools);
}

/** Match web's prose / Activity / prose without adding or rewriting SDK state. */
function splitAroundTools(message: Message): TranscriptMessage[] {
  if (message.role !== MessageRole.ASSISTANT || transcriptKind(message) !== "message")
    return [message];
  const { contentBlocks } = message;
  const hasSpawn = contentBlocks.some(
    (block) =>
      block.type === ContentBlockType.TOOL_CALL &&
      !!block.toolCallId &&
      isSpawnTool(block.toolName || ""),
  );
  const hasCalls = contentBlocks.some(
    ({ type, toolCallId }) => type === ContentBlockType.TOOL_CALL && toolCallId,
  );
  const hasText = contentBlocks.some(
    ({ type, content }) => type === ContentBlockType.TEXT && content?.trim(),
  );
  if (!hasCalls || (!hasText && !hasSpawn)) return [message];

  const slices: {
    kind: "work" | "spawn" | "text";
    first: number;
    blocks: Message["contentBlocks"];
  }[] = [];
  contentBlocks.forEach((block, index) => {
    const work = block.type === ContentBlockType.TOOL_CALL && !!block.toolCallId;
    const prose = block.type === ContentBlockType.TEXT && !!block.content?.trim();
    if (!work && !prose) return;
    const kind = work ? (isSpawnTool(block.toolName || "") ? "spawn" : "work") : "text";
    const last = slices.at(-1);
    if (last?.kind === kind && kind !== "spawn") last.blocks.push(block);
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
