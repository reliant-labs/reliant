import { expect, test } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";

import {
  ContentBlockType as B,
  DisplayStyle,
  MessageRole as R,
  ToolCallStatus as S,
} from "../src/gen/reliant/v1/chat_pb";
import { groupTurnWork } from "../src/lib/turn-work";

type Message = ChatState["messages"][number];
const msg = (id: string, role: R, thread = "chat", blocks: object[] = []): Message =>
  ({ id, role, thread, contentBlocks: blocks, attachments: [] }) as unknown as Message;
const call = (id: string, extra: object = {}) => ({
  type: B.TOOL_CALL,
  toolCallId: id,
  toolName: "shell",
  input: "secret input",
  ...extra,
});
const text = (content: string) => ({ type: B.TEXT, content });
const state = (messages: Message[], extra: Partial<ChatState> = {}): ChatState =>
  ({
    chatId: "chat",
    messages,
    streaming: {},
    toolCalls: new Map(),
    toolResults: {},
    threads: [],
    workflowStatus: {},
    ...extra,
  }) as ChatState;

test("only visible interleaved threads split chronological work", () => {
  const hidden = { ...msg("hidden", R.SYSTEM, "chat", [text("private")]), displayStyle: DisplayStyle.HIDDEN };
  const s = state([
    msg("a1", R.ASSISTANT, "node", [call("one")]),
    msg("child", R.ASSISTANT, "child", [call("child")]),
    hidden,
    msg("blank", R.ASSISTANT),
    msg("a2", R.ASSISTANT, "node", [call("two")]),
    msg("b", R.ASSISTANT, "chat", [call("three")]),
    msg("a3", R.ASSISTANT, "node", [call("four")]),
  ], { threads: [{ chat_id: "chat", thread: "child", origin: "spawn" } as ChatState["threads"][number]] });
  const work = groupTurnWork(s).byMessage;
  expect([...work].map(([id, turn]) => [id, turn.tools.map((tool) => tool.id)])).toEqual([
    ["a1", ["one", "two"]], ["b", ["three"]], ["a3", ["four"]],
  ]);
});

test("visible cross-thread prose and notices split work without changing same-thread anchors", () => {
  for (const boundary of [
    msg("prose", R.ASSISTANT, "chat", [text("Visible")]),
    { ...msg("notice", R.SYSTEM, "chat", [text("Warning")]), displayStyle: DisplayStyle.WARNING },
  ]) {
    const first = msg("a1", R.ASSISTANT, "node", [call("one")]);
    const next = msg("a2", R.ASSISTANT, "node", [call("two")]);
    expect([...groupTurnWork(state([first, next])).byMessage.keys()]).toEqual(["a1"]);
    const work = groupTurnWork(state([first, boundary, next])).byMessage;
    expect([...work.keys()]).toEqual(["a1", "a2"]);
    expect([...work.values()].map((turn) => turn.id)).toEqual(["a1", "a2"]);
  }
});

test("anchors work at the tool message and splits at prose", () => {
  const s = state(
    [
      msg("u1", R.USER),
      msg("a1", R.ASSISTANT, "chat", [call("c1")]),
      msg("a2", R.ASSISTANT, "chat", [text("answer"), call("c2", { toolCallStatus: S.CANCELLED })]),
      msg("u2", R.USER),
      msg("a3", R.ASSISTANT, "chat", [call("c3")]),
      msg("a4", R.ASSISTANT, "chat", [text("next")]),
    ],
    { toolResults: { c1: { content: "secret result", is_error: true } } },
  );
  const work = groupTurnWork(s).byMessage;
  expect([...work.keys()]).toEqual(["a1", "a2:work:1", "a3"]);
  expect(work.get("a1")).toEqual({
    id: "a1",
    tools: [{ id: "c1", name: "shell", status: "failed" }],
    agents: [],
  });
  expect(work.get("a2:work:1")?.tools[0].status).toBe("cancelled");
  expect(JSON.stringify([...work.values()])).not.toMatch(/secret/);
});

test("keeps a real tool-only anchor, moves it to streaming reply without changing work id, deduplicates saved stream", () => {
  const tool = msg("a", R.ASSISTANT, "", [call("c")]);
  const first = groupTurnWork(state([msg("u", R.USER), tool])).byMessage;
  expect(first.get("a")?.id).toBe("a");
  const streaming = msg("stream", R.ASSISTANT, "0", [text("reply")]);
  const second = groupTurnWork(
    state([msg("u", R.USER), tool], { streaming: { chat: streaming } }),
  ).byMessage;
  expect(second.get("a")?.id).toBe("a");
  expect(second.has("stream")).toBe(false);
  const duplicate = groupTurnWork(
    state([msg("u", R.USER), tool], { streaming: { chat: tool } }),
  ).byMessage;
  expect(duplicate.get("a")?.tools).toHaveLength(1);
});

test("joins spawned agents only by direct metadata and keeps thread turns separate", () => {
  const s = state(
    [
      msg("u", R.USER),
      msg("parent", R.ASSISTANT, "chat", [
        call("spawn", { childWorkflowId: "child", toolName: "spawn" }),
      ]),
      msg("cu", R.USER, "child"),
      msg("child-message", R.ASSISTANT, "child", [call("nested")]),
      msg("reply", R.ASSISTANT, "chat", [text("done")]),
    ],
    {
      threads: [
        {
          thread: "child",
          origin: "spawn",
          title: "Research",
          status: "running",
        } as ChatState["threads"][number],
      ],
      toolCalls: new Map([
        [
          "spawn",
          { id: "spawn", sessionId: "", toolName: "spawn", status: "completed", timestamp: "" },
        ],
      ]),
    },
  );
  const work = groupTurnWork(s).byMessage;
  expect(work.has("parent:spawn:0")).toBe(false);
  expect(work.get("child-message")?.tools.map((tool) => tool.id)).toEqual(["nested"]);
});

test("does not join globally keyed live data to an id reused in another turn", () => {
  const s = state(
    [
      msg("u1", R.USER),
      msg("a1", R.ASSISTANT, "chat", [call("same")]),
      msg("u2", R.USER),
      msg("a2", R.ASSISTANT, "chat", [call("same")]),
    ],
    {
      toolResults: { same: { content: "secret" } },
    },
  );
  const work = [...groupTurnWork(s).byMessage.values()];
  expect(work.map((turn) => turn.id)).toEqual(["a1", "a2"]);
  expect(work.map((turn) => turn.tools[0].status)).toEqual(["unknown", "unknown"]);
});

test("groups consecutive calls and uses message creation and durable completion timing", () => {
  const s = state([
    msg("u", R.USER),
    { ...msg("a", R.ASSISTANT, "chat", [
      call("one", { startedAt: "2026-01-01T00:00:01Z", completedAt: "2026-01-01T00:00:03Z" }),
    ]), createdAt: "2026-01-01T00:00:00Z" },
    msg("b", R.ASSISTANT, "chat", [
      call("two", { startedAt: "2026-01-01T00:00:01Z", completedAt: "2026-01-01T00:00:05Z" }),
    ]),
    msg("prose", R.ASSISTANT, "chat", [text("answer")]),
    msg("c", R.ASSISTANT, "chat", [call("three")]),
  ]);
  const grouped = groupTurnWork(s).byMessage;
  expect([...grouped.keys()]).toEqual(["a", "c"]);
  expect(grouped.get("a")).toMatchObject({
    startedAt: "2026-01-01T00:00:00.000Z",
    completedAt: "2026-01-01T00:00:05.000Z",
  });
  expect(grouped.get("a")?.tools).toHaveLength(2);
  expect(grouped.get("c")?.startedAt).toBeUndefined();
});

test("details require a unique loaded result in the call's source chat and thread", () => {
  const source = (id: string, role: R, chatId: string, thread: string, blocks: object[]) =>
    ({ ...msg(id, role, thread, blocks), chatId });
  const result = (id: string, content = "sample complete") => ({
    type: B.TOOL_RESULT, toolCallId: "c", id, content, index: 0,
  });
  const assistant = source("call", R.ASSISTANT, "chat", "0", [call("c", { id: "input", input: '{"sample":"ok"}' })]);
  const tool = source("result", R.TOOL, "chat", "", [result("output")]);
  const details = (s: ChatState) => groupTurnWork(s, undefined, true).byMessage.get("call")?.tools[0].detail;
  expect(details(state([assistant, tool]))).toMatchObject({ inputBlockId: "input", resultBlockId: "output", output: "sample complete" });
  const inheritedCall = { ...assistant, chatId: "parent", thread: "0" };
  const inheritedResult = { ...tool, chatId: "parent", thread: "parent" };
  expect(details(state([inheritedCall, inheritedResult]))).toMatchObject({ resultBlockId: "output", output: "sample complete" });
  expect(details(state([assistant], { streaming: { chat: tool } }))).toMatchObject({ resultBlockId: "output" });
  expect(details(state([assistant, tool], { streaming: { chat: { ...tool, contentBlocks: [result("other")] } } }))).toMatchObject({ resultBlockId: "output" });

  for (const invalid of [
    { ...tool, chatId: "foreign" },
    { ...tool, thread: "other" },
    { ...tool, chatId: "" },
    { ...tool, displayStyle: DisplayStyle.HIDDEN },
    { ...tool, contentBlocks: [result("")] },
    { ...tool, contentBlocks: [result("output"), result("other")] },
  ]) {
    expect(details(state([assistant, invalid]))).toMatchObject({ inputBlockId: "input", resultBlockId: undefined, output: undefined });
  }
  expect(details(state([{ ...assistant, chatId: "" }, tool]))?.resultBlockId).toBeUndefined();
  expect(details(state([assistant], { toolResults: { c: { block_id: "indexed", content: "sample complete" } } }))?.output).toBeUndefined();
});

test("details fail closed for call IDs duplicated in visible or filtered spawn messages", () => {
  const first = { ...msg("first", R.ASSISTANT, "chat", [call("c", { id: "input" })]), chatId: "chat" };
  const result = { ...msg("result", R.TOOL, "chat", [{ type: B.TOOL_RESULT, toolCallId: "c", id: "output", content: "sample complete" }]), chatId: "chat" };
  for (const thread of ["chat", "spawned"]) {
    const duplicate = { ...msg("duplicate", R.ASSISTANT, thread, [call("c")]), chatId: "chat" };
    const s = state([first, msg("boundary", R.USER), duplicate, result], {
      threads: [{ chat_id: "chat", thread: "spawned", origin: "spawn" } as ChatState["threads"][number]],
      toolResults: { c: { content: "sample complete" } },
    });
    const withoutDetails = groupTurnWork(s).byMessage;
    const withDetails = groupTurnWork(s, undefined, true).byMessage;
    expect([...withDetails.keys()]).toEqual([...withoutDetails.keys()]);
    expect([...withDetails.values()].map((turn) => turn.tools[0].status)).toEqual([...withoutDetails.values()].map((turn) => turn.tools[0].status));
    expect([...withDetails.values()].every((turn) => turn.tools[0].detail === undefined)).toBe(true);
  }
});

test("does not create an entry for a plain reply or thinking", () => {
  const s = state([
    msg("u", R.USER),
    msg("reply", R.ASSISTANT, "chat", [
      { type: B.THINKING, content: "Not activity" },
      text("No tools were needed."),
    ]),
  ]);
  expect(groupTurnWork(s).byMessage.size).toBe(0);
});
