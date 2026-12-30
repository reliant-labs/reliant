import { test, expect } from "@jest/globals";
import type { ChatState } from "@reliantlabs/sdk/client";
import { ContentBlockType, DisplayStyle, MessageRole } from "../src/gen/reliant/v1/chat_pb";
import { agentRunMessages, agentRuns } from "../src/lib/agent-runs";

const thread = (id: string, origin: string, status = "running") => ({
  chat_id: "chat",
  thread: id,
  origin,
  status,
});
const message = (id: string, threadId: string, text: string, displayStyle?: DisplayStyle) => ({
  id,
  chatId: "chat",
  thread: threadId,
  role: MessageRole.ASSISTANT,
  displayStyle,
  contentBlocks: [{ type: ContentBlockType.TEXT, content: text }],
});
const state = (partial: object) =>
  ({
    chatId: "chat",
    threads: [],
    messages: [],
    streaming: {},
    ...partial,
  }) as unknown as ChatState;

test("lists only server-identified agents, without inventing a status", () => {
  expect(
    agentRuns(
      state({
        threads: [
          { ...thread("foreign-root", "main", "failed"), chat_id: "other" },
          thread("root-workflow", "main", "completed"),
          thread("child", "spawn", "failed"),
          thread("node", "node"),
          { ...thread("other", "spawn"), chat_id: "other" },
        ],
      }),
    ),
  ).toEqual([
    { id: "root-workflow", title: "Main agent", status: "completed" },
    { id: "child", title: "Sub-agent", status: "failed" },
  ]);
  expect(agentRuns(state({}), "workflow")).toEqual([
    { id: "workflow", title: "Main agent", status: undefined },
  ]);
  expect(agentRuns(state({}))).toEqual([{ id: "0", title: "Main agent", status: undefined }]);
});

test("inspection stays within the exact thread and hides internal messages", () => {
  const s = state({
    threads: [thread("root-workflow", "main")],
    messages: [
      message("a", "", "main"),
      message("root", "root-workflow", "root message"),
      message("b", "child", "child"),
      message("c", "child", "secret", DisplayStyle.HIDDEN),
      { ...message("d", "child", "other chat"), chatId: "other" },
    ],
    streaming: { child: message("e", "child", "live") },
  });
  expect(agentRunMessages(s, "child")).toEqual([
    { id: "b", text: "child", markdown: true },
    { id: "e", text: "live", markdown: true },
  ]);
  expect(agentRunMessages(s, "root-workflow")).toEqual([
    { id: "a", text: "main", markdown: true },
    { id: "root", text: "root message", markdown: true },
  ]);
});
