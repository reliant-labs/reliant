// Copyright (c) 2026 Reliant Labs

import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";
import { ContentBlockType, DisplayStyle, MessageRole, MessageSchema, StreamingState } from "../../../gen/reliant/v1/chat_pb";
import { sortMessagesForDisplay } from "../../../lib/messageOrder";
import type { Message } from "../../../types/chat";
import { callStarts, withoutCallPlumbing } from "../callTimeline";
import { isLiveTurn, liveRows, publishLiveTranscript, usedText, useLiveTranscript, withLiveTurns, withToolUses } from "../liveTranscript";
import { VOICE_CHAT_BOOTSTRAP, relayMessage } from "../voiceChat";
import { initialVoiceState, type TranscriptEntry } from "../voiceSession";

let n = 0;
function msg(role: MessageRole, text: string, extra: { spoken?: boolean; hidden?: boolean; tool?: boolean; at?: string; thread?: string } = {}): Message {
  n++;
  return create(MessageSchema, {
    id: `m${n}`,
    seq: BigInt(n),
    role,
    chatId: "c1",
    thread: extra.thread ?? "c1",
    displayStyle: extra.spoken ? DisplayStyle.TRANSCRIPT : extra.hidden ? DisplayStyle.HIDDEN : undefined,
    createdAt: extra.at ?? "2026-12-22T10:00:00Z",
    contentBlocks: [
      ...(text ? [{ type: ContentBlockType.TEXT, content: text }] : []),
      ...(extra.tool ? [{ type: ContentBlockType.TOOL_CALL, toolName: "spawn", toolCallId: `t${n}` }] : []),
    ],
  });
}
const texts = (ms: Message[]) => ms.map((m) => m.contentBlocks[0]?.content || m.contentBlocks[0]?.toolName);

describe("withoutCallPlumbing", () => {
  it("leaves out the bootstrap, the voice agent's requests and their acknowledgements; keeps the sub-agent, its report and what was said", () => {
    const messages = [
      msg(MessageRole.USER, VOICE_CHAT_BOOTSTRAP),
      msg(MessageRole.ASSISTANT, "Ready."),
      msg(MessageRole.USER, "Write a poem", { spoken: true }),
      msg(MessageRole.USER, relayMessage("spawn", { prompt: "Write a poem" }, "r1")),
      msg(MessageRole.ASSISTANT, "", { tool: true }),
      msg(MessageRole.ASSISTANT, "On it.", { spoken: true }),
      msg(MessageRole.ASSISTANT, "Started the poem."),
      msg(MessageRole.SYSTEM, 'spawn "Poem" completed'),
      msg(MessageRole.ASSISTANT, "The poem: waves fold."),
    ];
    expect(texts(withoutCallPlumbing(messages))).toEqual(["Write a poem", "spawn", "On it.", 'spawn "Poem" completed', "The poem: waves fold."]);
  });

  it("a hidden note the live stream delivers inside the exchange does not bring the acknowledgement back", () => {
    const messages = [msg(MessageRole.USER, VOICE_CHAT_BOOTSTRAP), msg(MessageRole.SYSTEM, "Guidance for an empty project", { hidden: true }), msg(MessageRole.ASSISTANT, "Ready.")];
    expect(withoutCallPlumbing(messages)).toEqual([]);
    // As it streams: a placeholder that does not name its chat yet.
    const streaming = { ...messages[2], chatId: "", streamingState: StreamingState.STREAMING };
    expect(withoutCallPlumbing([...messages.slice(0, 2), streaming])).toEqual([]);
  });

  it("a notice while the call's chat starts stays, and the setup reply after it is still left out", () => {
    const messages = [msg(MessageRole.USER, VOICE_CHAT_BOOTSTRAP), msg(MessageRole.SYSTEM, "Waiting for your machine"), msg(MessageRole.ASSISTANT, "Ready.")];
    expect(texts(withoutCallPlumbing(messages))).toEqual(["Waiting for your machine"]);
  });

  it("a sub-agent's own rows neither end the exchange nor are hidden by it", () => {
    const messages = [
      msg(MessageRole.USER, relayMessage("spawn", { prompt: "Write a poem" }, "r1")),
      msg(MessageRole.USER, "Write a poem", { thread: "t-poem" }),
      msg(MessageRole.ASSISTANT, "Waves fold.", { thread: "t-poem" }),
      msg(MessageRole.ASSISTANT, "Started the poem."),
    ];
    expect(texts(withoutCallPlumbing(messages))).toEqual(["Write a poem", "Waves fold."]);
  });

  it("the answer to a message the person typed stays", () => {
    const messages = [msg(MessageRole.USER, relayMessage("spawn_status", {}, "r1")), msg(MessageRole.USER, "Hi"), msg(MessageRole.ASSISTANT, "Hello.")];
    expect(texts(withoutCallPlumbing(messages))).toEqual(["Hi", "Hello."]);
  });

  it("is the same array in a chat with no call", () => {
    const messages = [msg(MessageRole.USER, "Hi"), msg(MessageRole.ASSISTANT, "Hello.")];
    expect(withoutCallPlumbing(messages)).toBe(messages);
  });
});

describe("callStarts", () => {
  it("marks each call's first spoken turn, not every one", () => {
    const messages = [
      msg(MessageRole.USER, "a", { spoken: true, at: "2026-12-22T10:00:00Z" }),
      msg(MessageRole.ASSISTANT, "b", { spoken: true, at: "2026-12-22T10:00:05Z" }),
      msg(MessageRole.USER, "typed", { at: "2026-12-22T10:05:00Z" }),
      msg(MessageRole.USER, "c", { spoken: true, at: "2026-12-22T12:00:00Z" }),
    ];
    expect([...callStarts(messages)]).toEqual([messages[0].id, messages[3].id]);
  });
});

describe("what the voice looked up", () => {
  const used = (key: string, name: string, displayName: string | null, extra = {}) => ({ id: "call_1", key, after: "k1", displayName, name, args: "{}", at: 0, status: "ok" as const, startedAt: 0, ...extra });
  const said = { ...initialVoiceState(), transcript: [{ id: 1, key: "k1", at: 0, role: "user" as const, text: "Any mail?" }] };
  const lines = (ms: Message[]) => sortMessagesForDisplay(ms, "c1").map((m) => m.contentBlocks[0].content);

  it("is one quiet line under the turn it was for, which stays put when the turn is saved and more is said", () => {
    useLiveTranscript.setState({ chatId: null, rows: [], unheard: {}, uses: [] });
    publishLiveTranscript({ ...said, tools: [used("u1", "gmail_search", "Search Gmail"), used("u2", "gmail_search", "Search Gmail"), used("u3", "spawn", "Start a sub-agent"), used("u4", "slack_read", "Read a Slack channel", { status: "running" }), used("u5", "web_search", "Search the web", { status: "error" })] }, "c1");
    const { rows, uses } = useLiveTranscript.getState();
    expect(lines(withToolUses(rows, uses))).toEqual(["Any mail?", "Searched Gmail", "Couldn't search the web"]);
    const saved = [{ ...msg(MessageRole.USER, "Any mail?", { spoken: true }), id: "k1" }, msg(MessageRole.ASSISTANT, "One, from Anna.", { spoken: true })];
    expect(lines(withToolUses(saved, uses))).toEqual(["Any mail?", "Searched Gmail", "Couldn't search the web", "One, from Anna."]);
    // The next call's state knows none of them; they stay.
    publishLiveTranscript(initialVoiceState(), "c1");
    expect(useLiveTranscript.getState().uses).toHaveLength(2);
    expect(withToolUses(saved.slice(1), uses)).toHaveLength(1); // its turn is not loaded
  });

  it("reads as something done, and a verb it does not know is left as it is", () => {
    expect(usedText("Check your Inbox", true)).toBe("Checked your Inbox");
    expect(usedText("Read a file", true)).toBe("Read a file");
    expect(usedText("Translate a page", true)).toBe("Translate a page");
    expect(usedText("Check your Inbox", false)).toBe("Couldn't check your Inbox");
  });
});

describe("liveRows", () => {
  const agent = (extra: Partial<Extract<TranscriptEntry, { role: "agent" }>>): TranscriptEntry => ({
    id: 2, key: "k2", at: 0, role: "agent", kind: "reply", text: "Paris is it.", turnId: 2, cut: false, heardChars: null, spokenChars: 0, open: true, narration: false, ...extra,
  });
  const person: TranscriptEntry = { id: 1, key: "k1", at: 0, role: "user", text: "Capital?" };

  it("sorts after every stored message and before one still being sent", () => {
    const rows = liveRows({ ...initialVoiceState(), transcript: [person], partial: "and", partialKey: "k3" }, "c1");
    const stored = msg(MessageRole.USER, "old");
    const sending = { ...msg(MessageRole.USER, "typed"), id: "optimistic-1", seq: 999_998n };
    expect(sortMessagesForDisplay([sending, ...rows, stored], "c1").map((m) => m.id)).toEqual([stored.id, "k1", "k3", "optimistic-1"]);
    expect(rows.every(isLiveTurn)).toBe(true);
    expect(isLiveTurn({ ...rows[0], seq: 12n })).toBe(false);
    expect(rows[1].streamingState).toBe(StreamingState.STREAMING);
  });

  it("shows a reply only as far as it has been said, and never the greeting", () => {
    const of = (e: TranscriptEntry) => liveRows({ ...initialVoiceState(), transcript: [e] }, "c1").map((m) => m.contentBlocks[0].content);
    expect(of(agent({ spokenChars: 0 }))).toEqual([]);
    expect(of(agent({ spokenChars: 5 }))).toEqual(["Paris"]);
    expect(of(agent({ spokenChars: 12, open: false }))).toEqual(["Paris is it."]);
    expect(of(agent({ kind: "greeting", spokenChars: 12, open: false }))).toEqual([]);
    expect(of(agent({ open: false, cut: true, heardChars: 5 }))).toEqual(["Paris —"]); // as the server saves it
  });

  it("keeps the row objects that did not change, so only the moving one re-renders", () => {
    const first = liveRows({ ...initialVoiceState(), transcript: [person, agent({ spokenChars: 5 })] }, "c1");
    const next = liveRows({ ...initialVoiceState(), transcript: [person, agent({ spokenChars: 8 })] }, "c1", first);
    expect(next[0]).toBe(first[0]);
    expect(next[1]).not.toBe(first[1]);
    const saved = [msg(MessageRole.USER, "x")];
    expect(withLiveTurns(saved, [])).toBe(saved);
  });
});
