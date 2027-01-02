import type { ChatState } from "@reliantlabs/sdk/client";
import { ToolCallStatus } from "../gen/reliant/v1/chat_pb";
import { parseQuestion } from "./chat-action-questions";
import type { TranscriptMessage, TranscriptState } from "./transcript-rows";
import { heldMessages, toolCallOwners } from "./turn-work";

/** Index once per state; only question updates authorize text, never tool bodies. */
export function questionProjection(state: TranscriptState) {
  const owners = toolCallOwners(heldMessages(state));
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
    const question = id && owners.get(id)?.count === 1 ? questions.get(id) : undefined;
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
