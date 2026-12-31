// Shared deterministic SDK states for comparing the two actual transcript projections.
// Each delivery path ends at the same cursor and contains the same persisted rows.
import { create, type MessageInitShape } from "@bufbuild/protobuf";
import {
  createChatState,
  reduceChat,
  type ChatState,
} from "@reliantlabs/sdk/client";
import {
  AgentMessageKind,
  ContentBlockType as B,
  DisplayStyle,
  MessageRole as R,
  MessageSchema,
} from "../gen/reliant/v1/chat_pb";

const text = (content: string) => ({ type: B.TEXT, content });
const call = (id: string, toolName = "view") => ({
  type: B.TOOL_CALL,
  id: `block-${id}`,
  toolCallId: id,
  toolName,
  input: "{}",
});
type MessageInit = Exclude<
  MessageInitShape<typeof MessageSchema>,
  { $typeName: string }
>;
const msg = (
  id: string,
  seq: bigint,
  blocks: NonNullable<MessageInit["contentBlocks"]>,
  extra: MessageInit = {},
) =>
  create(MessageSchema, {
    id,
    seq,
    chatId: "chat",
    thread: "chat",
    role: R.ASSISTANT,
    contentBlocks: blocks,
    ...extra,
  });
const mail = (id: string, seq: bigint) =>
  msg(id, seq, [text(id)], {
    role: R.USER,
    sender: { threadId: "child", kind: AgentMessageKind.MESSAGE },
  });

export function transcriptParityStates(): ChatState[] {
  const messages = [
    msg("human", 1n, [text("Please investigate")], { role: R.USER }),
    msg("intro", 2n, [
      text("Looking"),
      call("before"),
      call("spawn", "spawn"),
      call("after"),
      call("run", "start_run"),
    ]),
    mail("mail-one", 3n),
    msg("hidden", 4n, [text("private context")], {
      displayStyle: DisplayStyle.HIDDEN,
    }),
    mail("mail-two", 5n),
    msg("warning", 6n, [text("Warning")], {
      role: R.SYSTEM,
      displayStyle: DisplayStyle.WARNING,
    }),
    mail("mail-three", 7n),
    mail("mail-four", 8n),
    msg("finish", 9n, [text("Done")]),
  ];
  const events = messages.map((message) => ({
    update_type: "message" as const,
    message,
  }));
  const initial = createChatState("chat");
  const snapshot = reduceChat(initial, {
    kind: "snapshot",
    updates: events,
    cursor: 9n,
  });
  const live = reduceChat(
    reduceChat(initial, {
      kind: "snapshot",
      updates: events.slice(0, 3),
      cursor: 3n,
    }),
    { kind: "updates", updates: events.slice(3), cursor: 9n },
  );
  const replay = reduceChat(
    reduceChat(initial, {
      kind: "snapshot",
      updates: events.slice(0, 5),
      cursor: 5n,
    }),
    { kind: "updates", updates: events.slice(3), cursor: 9n },
  );
  return [snapshot, live, replay];
}
