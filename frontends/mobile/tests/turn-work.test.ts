import { expect, test } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";

import {
  ContentBlockType as B,
  DisplayStyle,
  MessageRole as R,
  ToolCallStatus as S,
} from "../src/gen/reliant/v1/chat_pb";
import { transcriptWork } from "./transcript-work";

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
  const work = transcriptWork(s).byRow;
  expect([...work].map(([id, turn]) => [id, turn.tools.map((tool) => tool.id)])).toEqual([
    ["work-a1-0", ["one", "two"]], ["work-b-0", ["three"]], ["work-a3-0", ["four"]],
  ]);
});

test("visible cross-thread prose and notices split work without changing same-thread anchors", () => {
  for (const boundary of [
    msg("prose", R.ASSISTANT, "chat", [text("Visible")]),
    { ...msg("notice", R.SYSTEM, "chat", [text("Warning")]), displayStyle: DisplayStyle.WARNING },
  ]) {
    const first = msg("a1", R.ASSISTANT, "node", [call("one")]);
    const next = msg("a2", R.ASSISTANT, "node", [call("two")]);
    expect([...transcriptWork(state([first, next])).byRow.keys()]).toEqual(["work-a1-0"]);
    const work = transcriptWork(state([first, boundary, next])).byRow;
    expect([...work.keys()]).toEqual(["work-a1-0", "work-a2-0"]);
    expect([...work.values()].map((turn) => turn.id)).toEqual(["work-a1-0", "work-a2-0"]);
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
  const work = transcriptWork(s).byRow;
  expect([...work.keys()]).toEqual(["work-a1-0", "work-a2-1", "work-a3-0"]);
  expect(work.get("work-a1-0")).toEqual({
    id: "work-a1-0",
    tools: [{ id: "c1", name: "shell", status: "failed", state: "failed" }],
    agents: [],
  });
  expect(work.get("work-a2-1")?.tools[0].status).toBe("cancelled");
  expect(JSON.stringify([...work.values()])).not.toMatch(/secret/);
});

test("keeps a real tool-only anchor, moves it to streaming reply without changing work id, deduplicates saved stream", () => {
  const tool = msg("a", R.ASSISTANT, "", [call("c")]);
  const first = transcriptWork(state([msg("u", R.USER), tool])).byRow;
  expect(first.get("work-a-0")?.id).toBe("work-a-0");
  const streaming = msg("stream", R.ASSISTANT, "0", [text("reply")]);
  const second = transcriptWork(
    state([msg("u", R.USER), tool], { streaming: { chat: streaming } }),
  ).byRow;
  expect(second.get("work-a-0")?.id).toBe("work-a-0");
  expect(second.has("work-stream-0")).toBe(false);
  const duplicate = transcriptWork(
    state([msg("u", R.USER), tool], { streaming: { chat: tool } }),
  ).byRow;
  expect(duplicate.get("work-a-0")?.tools).toHaveLength(1);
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
  const work = transcriptWork(s).byRow;
  expect(work.has("work-parent-0")).toBe(false);
  expect(work.get("work-child-message-0")?.tools.map((tool) => tool.id)).toEqual(["nested"]);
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
  const work = [...transcriptWork(s).byRow.values()];
  expect(work.map((turn) => turn.id)).toEqual(["work-a1-0", "work-a2-0"]);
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
  const grouped = transcriptWork(s).byRow;
  expect([...grouped.keys()]).toEqual(["work-a-0", "work-c-0"]);
  expect(grouped.get("work-a-0")).toMatchObject({
    startedAt: "2026-01-01T00:00:00.000Z",
    completedAt: "2026-01-01T00:00:05.000Z",
  });
  expect(grouped.get("work-a-0")?.tools).toHaveLength(2);
  expect(grouped.get("work-c-0")?.startedAt).toBeUndefined();
});

test("details require a unique loaded result in the call's source chat and thread", () => {
  const source = (id: string, role: R, chatId: string, thread: string, blocks: object[]) =>
    ({ ...msg(id, role, thread, blocks), chatId });
  const result = (id: string, content = "sample complete") => ({
    type: B.TOOL_RESULT, toolCallId: "c", id, content, index: 0,
  });
  const assistant = source("call", R.ASSISTANT, "chat", "0", [call("c", { id: "input", input: '{"sample":"ok"}' })]);
  const tool = source("result", R.TOOL, "chat", "", [result("output")]);
  const details = (s: ChatState) => transcriptWork(s, true).byRow.get("work-call-0")?.tools[0].detail;
  expect(details(state([assistant, tool]))).toMatchObject({ inputBlockId: "input", resultBlockId: "output", output: "sample complete" });
  const inheritedCall = { ...assistant, chatId: "parent", thread: "0" };
  const inheritedResult = { ...tool, chatId: "parent", thread: "parent" };
  expect(details(state([inheritedCall, inheritedResult]))).toMatchObject({ resultBlockId: "output", output: "sample complete" });
  expect(details(state([assistant], { streaming: { chat: tool } }))).toMatchObject({ resultBlockId: "output" });
  expect(details(state([assistant, tool], { streaming: { chat: { ...tool, contentBlocks: [result("other", "streamed output")] } } }))).toMatchObject({ resultBlockId: "other", output: "streamed output" });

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
    const withoutDetails = transcriptWork(s).byRow;
    const withDetails = transcriptWork(s, true).byRow;
    expect([...withDetails.keys()]).toEqual([...withoutDetails.keys()]);
    expect([...withDetails.values()].map((turn) => turn.tools[0].status)).toEqual([...withoutDetails.values()].map((turn) => turn.tools[0].status));
    expect([...withDetails.values()].every((turn) => turn.tools[0].detail === undefined)).toBe(true);
  }
});

test("streaming calls cannot join live state or results owned by another thread", () => {
  const saved = { ...msg("a", R.ASSISTANT, "chat", [call("x")]), chatId: "chat" };
  const streaming = { ...saved, contentBlocks: [call("x"), call("y", { id: "visible-input" })] } as Message;
  const foreign = { ...msg("b", R.ASSISTANT, "spawned", [call("y")]), chatId: "chat" };
  const result = { ...msg("result", R.TOOL, "spawned", [
    { type: B.TOOL_RESULT, toolCallId: "y", id: "foreign-output", content: "foreign body" },
  ]), chatId: "chat" };
  for (const filtered of [false, true]) {
    const s = state([saved, foreign, result], {
      streaming: { chat: streaming },
      threads: filtered
        ? [{ chat_id: "chat", thread: "spawned", origin: "spawn" } as ChatState["threads"][number]]
        : [],
      toolCalls: new Map([["y", { id: "y", sessionId: "", toolName: "shell", status: "failed", timestamp: "" }]]),
      toolResults: { y: { block_id: "foreign-output", content: "foreign body", is_error: true } },
    });
    for (const includeDetails of [false, true]) {
      const work = transcriptWork(s, includeDetails).byRow;
      expect(work.has("work-b-0")).toBe(!filtered);
      const visible = work.get("work-a-0")!;
      expect(visible.tools.map(({ id }) => id)).toEqual(["x", "y"]);
      expect(visible.tools[1]).toEqual({
        id: "y", name: "shell", status: "unknown", state: "stopped",
        ...(includeDetails ? { label: "Ran", liveLabel: "Running" } : {}),
      });
      expect(JSON.stringify(visible)).not.toMatch(/foreign/);
    }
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
  expect(transcriptWork(s).byRow.size).toBe(0);
});
