import { expect, it } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";
import { ContentBlockType, MessageRole, ToolCallStatus } from "../src/gen/reliant/v1/chat_pb";
import { transcriptMessages } from "../src/lib/transcript-rows";
import { groupTurnWork } from "../src/lib/turn-work";
import { questionProjection } from "../src/lib/surfaced-question";

const surfacedQuestion = (
  state: ChatState,
  row: ReturnType<typeof transcriptMessages>[number],
  owner: boolean,
) => (owner ? questionProjection(state)(row) : null);

const metadata = JSON.stringify({ type: "ask_user", questions: [{ question: "Which?" }] });
const call = (id: string, name: string) => ({
  type: ContentBlockType.TOOL_CALL,
  toolCallId: id,
  toolName: name,
});
const message = {
  id: "m",
  chatId: "chat",
  thread: "chat",
  role: MessageRole.ASSISTANT,
  attachments: [],
  contentBlocks: [call("a", "view"), call("q", "ask_user"), call("b", "edit")],
} as unknown as ChatState["messages"][number];
const state = {
  chatId: "chat",
  messages: [message],
  streaming: {},
  toolCalls: new Map(),
  toolResults: {},
  threads: [],
  workflowStatus: {},
  pendingQuestions: [],
  asyncQuestions: [],
} as unknown as ChatState;
const question = {
  question_id: "question",
  chat_id: "chat",
  workflow_id: "chat",
  step_id: "step",
  status: "pending" as const,
  async: true,
  tool_call_id: "q",
  metadata,
  update_type: "question" as const,
};

it("splits ordinary tools around the same ask event without moving them", () => {
  const rows = transcriptMessages(state, true);
  expect(transcriptMessages(state, false)).toHaveLength(1);
  expect(
    groupTurnWork(state, transcriptMessages(state, false))
      .byMessage.get("m")
      ?.tools.map((t) => t.id),
  ).toEqual(["a", "q", "b"]);
  expect(rows.map((r) => (r.surfacedQuestion ? "question" : "work"))).toEqual([
    "work",
    "question",
    "work",
  ]);
  const work = groupTurnWork(state, rows).byMessage;
  expect(rows.map((r) => work.get(r.id)?.tools.map((t) => t.id) ?? [])).toEqual([["a"], [], ["b"]]);
});

it("uses only unambiguous same-chat question state and never infers an answer", () => {
  const row = transcriptMessages(state, true)[1];
  expect(surfacedQuestion({ ...state, asyncQuestions: [question] }, row, true)).toMatchObject({
    status: "Question for you · not blocking",
    text: "Which?",
  });
  expect(
    surfacedQuestion(
      {
        ...state,
        asyncQuestions: [{ ...question, status: "resolved", withdrawn_reason: "No longer needed" }],
      },
      row,
      true,
    ),
  ).toMatchObject({ status: "Question withdrawn", text: "Which?" });
  expect(
    surfacedQuestion({ ...state, asyncQuestions: [{ ...question, status: "resolved" }] }, row, true)
      ?.status,
  ).not.toMatch(/answered/i);
  expect(
    surfacedQuestion({ ...state, asyncQuestions: [{ ...question, metadata: "bad" }] }, row, true)
      ?.text,
  ).toBeUndefined();
  expect(
    surfacedQuestion({ ...state, asyncQuestions: [{ ...question, chat_id: "other" }] }, row, true)
      ?.status,
  ).not.toMatch(/not blocking/);
  expect(
    surfacedQuestion(
      { ...state, messages: [message, { ...message, id: "other" }], asyncQuestions: [question] },
      row,
      true,
    )?.status,
  ).not.toMatch(/not blocking/);
  expect(
    surfacedQuestion(
      state,
      {
        ...row,
        contentBlocks: [{ ...row.contentBlocks[0], toolCallStatus: ToolCallStatus.COMPLETED }],
      },
      true,
    )?.status,
  ).toBe("Question asked");
  expect(surfacedQuestion(state, row, false)).toBeNull();
});
