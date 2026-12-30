import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { expect, it } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";
import {
  AgentMessageKind,
  ContentBlockType as B,
  DisplayStyle,
  MessageRole as R,
  MessageSchema,
} from "../src/gen/reliant/v1/chat_pb";
import { isRoutineAgentMail, transcriptMessages } from "../src/lib/transcript-rows";
import { groupTurnWork } from "../src/lib/turn-work";

const text = (content: string) => ({ type: B.TEXT, content });
const call = (toolCallId: string) => ({
  id: `block-${toolCallId}`,
  type: B.TOOL_CALL,
  toolCallId,
  toolName: "view",
  bodyElided: true,
});
type MessageInit = Exclude<MessageInitShape<typeof MessageSchema>, { $typeName: string }>;
const message = (
  id: string,
  contentBlocks: NonNullable<MessageInit["contentBlocks"]>,
  fields: MessageInit = {},
) =>
  create(MessageSchema, {
    chatId: "chat",
    thread: "root",
    role: R.ASSISTANT,
    ...fields,
    id,
    contentBlocks,
  });
const stateOf = (messages: ChatState["messages"], extra: Partial<ChatState> = {}) =>
  ({
    chatId: "chat",
    messages,
    streaming: {},
    threads: [],
    toolCalls: new Map(),
    toolResults: {},
    workflowStatus: {},
    ...extra,
  }) as ChatState;

it("interleaves prose and Activity in block order, with attachments once", () => {
  const state = stateOf([
    message("reply", [text("First"), call("one"), text("Between"), call("two"), text("Last")], {
      attachments: [{ id: "file" }],
    }),
  ]);
  const rows = transcriptMessages(state);
  expect(rows.map((row) => row.id)).toEqual([
    "reply",
    "reply:work:1",
    "reply:text:2",
    "reply:work:3",
    "reply:text:4",
  ]);
  expect(rows.map((row) => row.attachments.length)).toEqual([0, 0, 0, 0, 1]);
  expect([...groupTurnWork(state, rows).byMessage.keys()]).toEqual([
    "reply:work:1",
    "reply:work:3",
  ]);
});

it("keeps sibling and inherited context while taking spawned prose out of the default thread", () => {
  const child = message("child", [text("Child prose")], { thread: "spawn" });
  const parent = message("parent", [text("Main")]);
  const sibling = message("sibling", [text("Sibling")], { thread: "sibling" });
  const inherited = message("inherited", [text("Before the branch")], {
    chatId: "older",
    thread: "older",
  });
  const state = stateOf([inherited, parent, sibling], {
    streaming: { parent, child },
    threads: [
      { chat_id: "chat", thread: "spawn", origin: "spawn" },
      { chat_id: "another", thread: "sibling", origin: "spawn" },
    ] as ChatState["threads"],
  });
  expect(transcriptMessages(state).map((row) => row.id)).toEqual([
    "inherited",
    "parent",
    "sibling",
  ]);
});

it("folds ordinary reports alongside work but keeps warnings and standalone mail visible", () => {
  const report = (id: string, displayStyle?: DisplayStyle) =>
    message(id, [text(id)], {
      role: R.USER,
      displayStyle,
      sender: { threadId: "spawn", kind: AgentMessageKind.COMPLETION },
    });
  const state = stateOf([
    message("tool", [call("one")]),
    report("routine"),
    report("warn", DisplayStyle.WARNING),
    report("standalone"),
  ]);
  const { byMessage, foldedReports } = groupTurnWork(state);
  expect([...foldedReports]).toEqual(["routine"]);
  expect(byMessage.get("tool")?.reports).toEqual([
    { id: "routine", text: "routine", afterTools: 1 },
  ]);
});

it.each([
  ['spawn "research" completed', true],
  ['spawn "say \\"hello\\"" completed', true],
  ['spawn "research" failed', false],
  ['spawn "research" completed extra', false],
  ['spawn "unclosed completed', false],
  ['spawn "two\nlines" completed', false],
])("classifies legacy completion grammar %s", (body, expected) => {
  const event = message("notice", [text(body)], { role: R.SYSTEM, displayStyle: DisplayStyle.INFO });
  expect(isRoutineAgentMail(event)).toBe(expected);
  const { foldedReports } = groupTurnWork(stateOf([message("tool", [call("one")]), event]));
  expect(foldedReports.has("notice")).toBe(expected);
});

it("exposes authorized body descriptors only for visible, unambiguous tool calls", () => {
  const visible = message("tool", [call("one")]);
  const hidden = message("hidden", [call("hidden")], { displayStyle: DisplayStyle.HIDDEN });
  const state = stateOf([visible, hidden], {
    toolResults: { one: { block_id: "result", content: "stub", elided: true } },
  });
  expect(groupTurnWork(state).byMessage.get("tool")?.tools[0]?.detail).toBeUndefined();
  const owner = groupTurnWork(state, transcriptMessages(state), true);
  expect(owner.byMessage.has("hidden")).toBe(false);
  expect(owner.byMessage.get("tool")?.tools[0]?.detail).toMatchObject({
    inputBlockId: "block-one",
    resultBlockId: "result",
    inputElided: true,
    outputElided: true,
    output: undefined,
  });
});
