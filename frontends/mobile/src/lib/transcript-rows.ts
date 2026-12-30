import { isLegacySpawnCompletion } from "@reliantlabs/app-core/legacy-activity";
import type { ChatState } from "@reliantlabs/sdk/client";

import {
  AgentMessageKind,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
} from "../gen/reliant/v1/chat_pb";
import { transcriptKind } from "./transcript-visibility";

type Message = ChatState["messages"][number];
export type TranscriptMessage = Message & { continuation?: boolean };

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
  if (
    !contentBlocks.some(
      ({ type, toolCallId }) => type === ContentBlockType.TOOL_CALL && toolCallId,
    ) ||
    !contentBlocks.some(({ type, content }) => type === ContentBlockType.TEXT && content?.trim())
  )
    return [message];

  const slices: { work: boolean; first: number; blocks: Message["contentBlocks"] }[] = [];
  contentBlocks.forEach((block, index) => {
    const work = block.type === ContentBlockType.TOOL_CALL && !!block.toolCallId;
    const prose = block.type === ContentBlockType.TEXT && !!block.content?.trim();
    if (!work && !prose) return;
    const last = slices.at(-1);
    if (last?.work === work) last.blocks.push(block);
    else slices.push({ work, first: index, blocks: [block] });
  });
  let firstProse = true;
  let lastProse = slices.length - 1;
  while (slices[lastProse]?.work) lastProse--;
  return slices.map((slice, index) => {
    // Keep the existing text row key when tools arrive in a streaming message.
    const id =
      !slice.work && firstProse
        ? message.id
        : `${message.id}:${slice.work ? "work" : "text"}:${slice.first}`;
    if (!slice.work) firstProse = false;
    return {
      ...message,
      id,
      contentBlocks: slice.blocks,
      continuation: index !== lastProse,
      attachments: index === lastProse ? message.attachments : [],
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
