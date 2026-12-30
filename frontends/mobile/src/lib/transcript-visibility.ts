import type { ChatState } from "@reliantlabs/sdk/client";

import { ContentBlockType, DisplayStyle, MessageRole } from "../gen/reliant/v1/chat_pb";

type Message = ChatState["messages"][number];

/** Presentation only: internal messages remain in the session for work and actions. */
export function transcriptKind(message: Message): "message" | "notice" | "compaction" | "hidden" {
  if (message.displayStyle === DisplayStyle.HIDDEN) return "hidden";
  if (message.role === MessageRole.USER) return "message";
  if (message.role === MessageRole.SYSTEM) {
    const text = message.contentBlocks.find(
      (block) => block.type === ContentBlockType.TEXT,
    )?.content;
    if (text?.startsWith("This session is being continued from a previous conversation"))
      return "compaction";
  }
  if (
    message.displayStyle === DisplayStyle.INFO ||
    message.displayStyle === DisplayStyle.WARNING ||
    message.displayStyle === DisplayStyle.SUCCESS
  )
    return "notice";
  return message.role === MessageRole.ASSISTANT ? "message" : "hidden";
}
