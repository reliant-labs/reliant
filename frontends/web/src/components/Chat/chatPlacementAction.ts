import type { Chat } from "@/api/client";
import { ChatState } from "@/gen/reliant/v1/chat_pb";

export const CONTINUE_IN_PROJECT_LABEL = "Continue in a project…";

/** All entry points distinguish a regular-chat copy from an in-place project move. */
export function chatPlacementAction(chat: Pick<Chat, "generalChat" | "viewerAccess" | "state"> | undefined) {
  if (!chat || chat.viewerAccess || chat.state === ChatState.ARCHIVED) return undefined;
  return chat.generalChat
    ? { kind: "continue", label: CONTINUE_IN_PROJECT_LABEL } as const
    : { kind: "move", label: "Move to project…" } as const;
}
