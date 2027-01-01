import { create, type MessageInitShape } from "@bufbuild/protobuf";
import { expect, it } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";
import { agentMailFixture } from "../../../packages/app-core/test/agent-mail-fixture";
import {
  AgentMessageKind,
  ContentBlockType as B,
  DisplayStyle,
  MessageRole as R,
  MessageSchema,
} from "../src/gen/reliant/v1/chat_pb";
import { isRoutineAgentMail, transcriptMessages } from "../src/lib/transcript-rows";
import { groupTurnWork } from "../src/lib/turn-work";
import { activeSpawns, spawnProjection } from "../src/lib/spawn-activity";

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

it("surfaces a wait in chronological order and returns a late refusal to work", () => {
  const wait = { ...call("wait"), toolName: "wait_for", input: '{"title":"private"}' };
  const state = stateOf([message("reply", [text("Before"), call("one"), wait, call("two"), text("After")])]);
  const rows = transcriptMessages(state);
  expect(rows.map((row) => row.id)).toEqual(["reply", "reply:work:1", "reply:wait:2", "reply:work:3", "reply:text:4"]);
  expect(rows[2].surfacedWait).toBe(true);
  expect([...groupTurnWork(state, rows).byMessage.keys()]).toEqual(["reply:work:1", "reply:work:3"]);
  const refused = { ...state, toolResults: { wait: { content: "refused", is_error: true } } };
  const refusedRows = transcriptMessages(refused);
  expect(refusedRows.some((row) => row.surfacedWait)).toBe(false);
  expect(groupTurnWork(refused, refusedRows).byMessage.get("reply:work:1")?.tools).toHaveLength(3);
  const other = stateOf([message("other", [{ ...wait, toolName: "wait_for_machine" }])]);
  expect(transcriptMessages(other).some((row) => row.surfacedWait)).toBe(false);
});

it("surfaces spawn between routine folds and resolves child terminal state", () => {
  const spawn = {
    ...call("spawn"),
    toolName: "mcp__reliant__spawn",
    childWorkflowId: "child",
    input: '{"title":"Research"}',
    bodyElided: false,
  };
  const state = stateOf(
    [message("reply", [call("one"), spawn, call("two")], { attachments: [{ id: "file" }] })],
    {
      threads: [
        {
          chat_id: "chat",
          thread: "child",
          origin: "spawn",
          title: "Research",
          status: "running",
          created_at: "2026-01-01T00:00:00Z",
        } as ChatState["threads"][number],
      ],
      workflowStatus: {
        child: {
          status: "completed",
          timestamp: "2026-01-01T00:01:10Z",
        } as ChatState["workflowStatus"][string],
      },
    },
  );
  const rows = transcriptMessages(state);
  expect(rows.map((row) => row.id)).toEqual(["reply:work:0", "reply:spawn:1", "reply:work:2"]);
  expect(rows.map((row) => row.attachments.length)).toEqual([0, 0, 1]);
  expect([...groupTurnWork(state, rows).byMessage.keys()]).toEqual([
    "reply:work:0",
    "reply:work:2",
  ]);
  expect(spawnProjection(state)(rows[1])).toMatchObject({
    name: "Research",
    status: "completed",
    completedAt: "2026-01-01T00:01:10Z",
  });
  expect(activeSpawns(state)).toEqual([]);
  const live = { ...state, workflowStatus: {} };
  expect(spawnProjection(live)(rows[1])?.status).toBe("running");
  expect(activeSpawns(live)).toMatchObject([{ id: "child", name: "Research" }]);
});

it.each(["running", "active"])(
  "excludes a %s child from the roster when its workflow pauses",
  (status) => {
    for (const workflowId of [undefined, "child-workflow"]) {
      const state = stateOf(
        [message("reply", [{ ...call("spawn"), toolName: "spawn", childWorkflowId: "child" }])],
        {
          threads: [
            {
              chat_id: "chat",
              thread: "child",
              workflow_id: workflowId,
              origin: "spawn",
              status,
            } as ChatState["threads"][number],
          ],
        },
      );
      expect(activeSpawns(state)).toHaveLength(1);
      const paused = {
        ...state,
        workflowStatus: {
          [workflowId || "child"]: {
            status: "paused",
            timestamp: "2026-01-01T00:01:10Z",
          } as ChatState["workflowStatus"][string],
        },
      };
      expect(spawnProjection(paused)(transcriptMessages(paused)[0])?.status).toBe("paused");
      expect(activeSpawns(paused)).toEqual([]);
      expect(paused.threads[0].status).toBe(status);
    }
  },
);

it("does not join a reused spawn call to another child", () => {
  const spawn = { ...call("same"), toolName: "spawn", childWorkflowId: "child" };
  const state = stateOf([message("one", [spawn]), message("two", [spawn])], {
    threads: [
      {
        chat_id: "chat",
        thread: "child",
        origin: "spawn",
        title: "Private child",
        status: "running",
      } as ChatState["threads"][number],
    ],
    workflowStatus: { child: { status: "failed" } as ChatState["workflowStatus"][string] },
  });
  expect(spawnProjection(state)(transcriptMessages(state)[0])).toMatchObject({
    name: "Sub-agent",
    status: "pending",
  });
});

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

it.each(agentMailFixture)("classifies shared agent-mail boundary: $name", (fixture) => {
  const event = message("mail", [text("report")], {
    role: R.USER,
    sender: { threadId: fixture.threadId, kind: fixture.kind as AgentMessageKind },
    displayStyle: "warning" in fixture && fixture.warning ? DisplayStyle.WARNING : DisplayStyle.UNSPECIFIED,
    attachments: "attachment" in fixture && fixture.attachment ? [{ id: "file" }] : [],
  });
  expect(isRoutineAgentMail(event)).toBe(fixture.expected);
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
  const event = message("notice", [text(body)], {
    role: R.SYSTEM,
    displayStyle: DisplayStyle.INFO,
  });
  expect(isRoutineAgentMail(event)).toBe(expected);
  const { foldedReports } = groupTurnWork(stateOf([message("tool", [call("one")]), event]));
  expect(foldedReports.has("notice")).toBe(expected);
});

it("exposes authorized body descriptors only for visible, unambiguous tool calls", () => {
  const visible = message("tool", [call("one")]);
  const hidden = message("hidden", [call("hidden")], { displayStyle: DisplayStyle.HIDDEN });
  const result = message("tool-result", [
    { id: "result", type: B.TOOL_RESULT, toolCallId: "one", content: "stub", bodyElided: true },
  ], { role: R.TOOL });
  const state = stateOf([visible, hidden, result]);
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
