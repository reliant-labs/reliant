import { create } from "@bufbuild/protobuf";
import type { ChatState } from "@reliantlabs/sdk/client";
import { createChatState, reduceChat } from "../../../sdk/ts/src/client/chat-reducer";
import {
  transcriptParityStates as buildStates,
  type ParityMessage,
} from "../../../packages/app-core/test/transcript-parity-fixture";
import {
  AgentMessageKind,
  ContentBlockType as B,
  DisplayStyle,
  MessageRole as R,
  MessageSchema,
} from "../src/gen/reliant/v1/chat_pb";

export function transcriptParityStates() {
  return buildStates({
    message: (m: ParityMessage) =>
      create(MessageSchema, {
        id: m.id,
        seq: BigInt(m.seq),
        chatId: "chat",
        thread: m.thread ?? "chat",
        role: m.role === "user" ? R.USER : m.role === "system" ? R.SYSTEM : R.ASSISTANT,
        displayStyle:
          m.style === "hidden"
            ? DisplayStyle.HIDDEN
            : m.style === "warning"
              ? DisplayStyle.WARNING
              : DisplayStyle.UNSPECIFIED,
        sender: m.mail ? { threadId: "child", kind: AgentMessageKind.MESSAGE } : undefined,
        contentBlocks: m.blocks.map((block) =>
          "text" in block
            ? { type: B.TEXT, content: block.text }
            : {
                type: B.TOOL_CALL,
                id: `block-${block.call}`,
                toolCallId: block.call,
                toolName: block.tool ?? "view",
                input: "{}",
              },
        ),
      }),
    initial: () => createChatState("chat"),
    snapshot: (state, messages, cursor) =>
      reduceChat(state, {
        kind: "snapshot",
        updates: messages.map((message) => ({ update_type: "message", message })),
        cursor,
      }),
    updates: (state, messages, cursor) =>
      reduceChat(state, {
        kind: "updates",
        updates: messages.map((message) => ({ update_type: "message", message })),
        cursor,
      }),
  }).map((state) => ({
    ...state,
    threads: [{ chat_id: "chat", thread: "child", origin: "spawn" } as ChatState["threads"][number]],
  }));
}
