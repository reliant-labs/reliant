import type { ChatState } from "@reliantlabs/sdk/client";
import { ContentBlockType, ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import { parseQuestion } from "./chat-action-questions";
import type { TranscriptMessage } from "./transcript-rows";

/** Index once per state; only question updates authorize text, never tool bodies. */
export function questionProjection(state: ChatState) {
  const saved = new Set(state.messages.map((message) => message.id));
  const owners = new Map<string, number>();
  for (const message of [
    ...state.messages,
    ...Object.values(state.streaming).filter((m) => !saved.has(m.id)),
  ]) {
    for (const block of message.contentBlocks) {
      if (block.type === ContentBlockType.TOOL_CALL && block.toolCallId)
        owners.set(block.toolCallId, (owners.get(block.toolCallId) ?? 0) + 1);
    }
  }
  const questions = new Map<string, ChatState["asyncQuestions"][number] | null>();
  for (const question of [...state.pendingQuestions, ...state.asyncQuestions]) {
    const id = question.tool_call_id;
    if (!id || question.chat_id !== state.chatId) continue;
    questions.set(id, questions.has(id) ? null : question);
  }
  return (row: TranscriptMessage): { status: string; text?: string } | null => {
    if (!row.surfacedQuestion) return null;
    const block = row.contentBlocks[0];
    const id = block?.toolCallId;
    const question = id && owners.get(id) === 1 ? questions.get(id) : undefined;
    const text = parseQuestion(question?.metadata)
      ?.items.map((item) => item.question)
      .join("\n\n");
    let status = "Question";
    if (question?.status === "pending")
      status = question.async ? "Question for you · not blocking" : "Question for you";
    else if (question?.status === "resolved" && question.withdrawn_reason)
      status = "Question withdrawn";
    else if (
      [ToolCallStatus.COMPLETED, ToolCallStatus.FAILED, ToolCallStatus.CANCELLED].includes(
        block?.toolCallStatus ?? ToolCallStatus.UNSPECIFIED,
      )
    )
      status = "Question asked";
    return { status, ...(text ? { text } : {}) };
  };
}
