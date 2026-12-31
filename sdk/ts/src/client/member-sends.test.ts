/**
 * A chat member's pending send (`optimistic-member-*`, send-ids.ts) in the
 * transcript reducer: it stays until something names it — the saved message
 * under its id, or the drain announcement listing its queued row — and other
 * people's messages, the member's own later ones, a snapshot, and any message
 * with the same words leave it be.
 *
 * The ids are the ones the server really produces: the queued row's id (what
 * the send's response names) is not the saved message's id (the drain saves
 * under a new one).
 */
import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { createChatState, reduceChat } from "./chat-reducer.js";
import type { ChatState } from "./chat-state.js";
import { decodeChatUpdate } from "./decode.js";
import type { ChatUpdate } from "./events.js";
import { memberSendId, optimisticSendId, undeliveredSendId } from "./send-ids.js";
import type { Message } from "./types.js";
import { CHAT, updateData } from "../test/scripted-server.js";
import { ChatUpdateDataSchema, ChatUpdateType, type ChatUpdateData } from "../gen/reliant/v1/streaming_pb.js";

const env = { now: () => "2026-02-02T00:00:00.000Z" };
const DANA = "user-dana";
const ALEX = "user-alex";

const decode = (...data: unknown[]): ChatUpdate[] =>
  data.map((d) => decodeChatUpdate(create(ChatUpdateDataSchema, d as never) as ChatUpdateData)!).filter(Boolean);
const apply = (state: ChatState, ...data: unknown[]) =>
  reduceChat(state, { kind: "updates", updates: decode(...data), cursor: state.cursor + 1n }, env);
const snapshot = (state: ChatState, ...data: unknown[]) =>
  reduceChat(state, { kind: "snapshot", updates: decode(...data), cursor: 10n }, env);

const saved = (seq: number, id: string, text: string, author?: string) =>
  updateData(ChatUpdateType.MESSAGE, seq, id, {
    message: {
      id,
      chat_id: CHAT,
      role: 1,
      seq,
      thread: "",
      streaming_state: 2,
      created_at: `2026-01-01T00:00:${String(seq).padStart(2, "0")}.000Z`,
      content_blocks: [{ id: `${id}-b0`, type: 1, index: 0, content: text }],
      ...(author ? { author_user_id: author } : {}),
    },
  });
const drained = (seq: number, ...rowIds: string[]) =>
  updateData(ChatUpdateType.AGENT_MESSAGES_DRAINED, seq, "drain", { thread: "", message_ids: rowIds });

const bubble = (id: string, text: string, author: string | undefined, at: string): Message =>
  ({
    id,
    chatId: "",
    role: 1,
    contentBlocks: [{ id: "", index: 0, type: 1, content: text }],
    createdAt: at,
    updatedAt: at,
    streamingState: 2,
    seq: 999998n,
    thread: "",
    sequenceNumber: 0n,
    attachments: [],
    ...(author ? { authorUserId: author } : {}),
  }) as unknown as Message;
const withBubbles = (state: ChatState, ...bubbles: Message[]): ChatState => ({ ...state, messages: [...state.messages, ...bubbles] });
const ids = (s: ChatState) => s.messages.map((m) => m.id);

// Two queued sends of Dana's: rows r-1 and r-2 (the responses' ids), saved by
// the drain as s-1 and s-2.
const ROW_1 = "row-1";
const ROW_2 = "row-2";
const history = () => snapshot(createChatState(CHAT), saved(1, "m-1", "hello", ALEX));
const twoQueued = () =>
  withBubbles(
    history(),
    bubble(memberSendId(ROW_1), "first", DANA, "2026-01-01T00:00:02.000Z"),
    bubble(memberSendId(ROW_2), "second", DANA, "2026-01-01T00:00:03.000Z"),
  );

describe("a member's pending send", () => {
  it("is retired by the drain that delivers it, and no other", () => {
    const s = apply(twoQueued(), saved(4, "s-1", "first", DANA), drained(5, ROW_1));
    expect(ids(s)).toEqual(["m-1", "s-1", memberSendId(ROW_2)]);
  });

  it("survives someone else's message, and the member's own next one", () => {
    let s = apply(twoQueued(), saved(4, "m-2", "from alex", ALEX));
    expect(ids(s)).toContain(memberSendId(ROW_1));
    expect(ids(s)).toContain(memberSendId(ROW_2));
    s = apply(s, saved(5, "m-3", "sent straight", DANA));
    expect(ids(s)).toContain(memberSendId(ROW_1));
    expect(ids(s)).toContain(memberSendId(ROW_2));
  });

  it("survives a snapshot taken before the drain", () => {
    const s = snapshot(twoQueued(), saved(1, "m-1", "hello", ALEX), saved(4, "m-2", "from alex", ALEX));
    expect(ids(s)).toEqual(["m-1", "m-2", memberSendId(ROW_1), memberSendId(ROW_2)]);
  });

  it("is never taken for another message with the same short words", () => {
    // "ok" from the member's other device, from history this client never
    // loaded, and from someone else: none says it is this send.
    const pending = withBubbles(history(), bubble(memberSendId(ROW_1), "ok", DANA, "2026-01-01T00:00:09.000Z"));
    const older = [saved(2, "m-older", "ok", DANA), saved(3, "m-alex", "ok", ALEX)];
    expect(ids(snapshot(pending, saved(1, "m-1", "hello", ALEX), ...older))).toEqual([
      "m-1",
      "m-older",
      "m-alex",
      memberSendId(ROW_1),
    ]);
    expect(ids(apply(pending, ...older))).toContain(memberSendId(ROW_1));
  });

  it("sent straight to the transcript, is retired by the saved message under its id", () => {
    const s = withBubbles(history(), bubble(memberSendId("saved-1"), "now", DANA, "2026-01-01T00:00:02.000Z"));
    expect(ids(apply(s, saved(4, "m-2", "from alex", ALEX)))).toContain(memberSendId("saved-1"));
    expect(ids(apply(s, saved(4, "saved-1", "now", DANA)))).toEqual(["m-1", "saved-1"]);
  });
});

describe("the owner's pending send is unchanged", () => {
  it("is retired by any arriving user message, and replaced by a snapshot", () => {
    const s = withBubbles(history(), bubble(optimisticSendId("c-1"), "mine", undefined, "2026-01-01T00:00:02.000Z"));
    expect(ids(apply(s, saved(4, "m-2", "anything", ALEX)))).toEqual(["m-1", "m-2"]);
    expect(ids(apply(s, drained(4, "c-1")))).toEqual(["m-1", optimisticSendId("c-1")]);
    expect(ids(snapshot(s, saved(1, "m-1", "hello", ALEX)))).toEqual(["m-1"]);
  });
});

describe("a member's undelivered message", () => {
  const undelivered = () =>
    withBubbles(history(), bubble(undeliveredSendId(ROW_1), "first", DANA, "2026-01-01T00:00:02.000Z"));

  it("survives a snapshot, and messages with its words", () => {
    expect(ids(snapshot(undelivered(), saved(1, "m-1", "hello", ALEX), saved(4, "m-2", "first", DANA)))).toEqual([
      "m-1",
      "m-2",
      undeliveredSendId(ROW_1),
    ]);
    expect(ids(apply(undelivered(), saved(4, "m-2", "first", DANA)))).toContain(undeliveredSendId(ROW_1));
  });

  // Sent again from another tab, it is delivered under the same row id.
  it("goes when that row is delivered after all", () => {
    expect(ids(apply(undelivered(), saved(4, "s-1", "first", DANA), drained(5, ROW_1)))).toEqual(["m-1", "s-1"]);
    expect(ids(apply(undelivered(), saved(4, ROW_1, "first", DANA)))).toEqual(["m-1", ROW_1]);
  });
});
