import { create as createMessage, type MessageInitShape } from "@bufbuild/protobuf";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { QueryClientProvider, type QueryClient } from "@tanstack/react-query";
import { useLayoutEffect } from "react";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { WorkflowExecutionSchema } from "../src/gen/reliant/v1/chat_pb";
import { createQueryClient } from "../src/lib/query-client";
import { startingAgent, useAgentThreads } from "../src/lib/use-agent-threads";

const mockRuns = jest.fn<(request: unknown) => Promise<unknown>>();
jest.mock("../src/lib/chats", () => ({
  chats: { getWorkflowExecutions: (request: unknown) => mockRuns(request) },
}));

const run = (thread: string, init: MessageInitShape<typeof WorkflowExecutionSchema> = {}) =>
  createMessage(WorkflowExecutionSchema, {
    thread,
    origin: "spawn",
    threadTitle: `Agent ${thread}`,
    ...init,
  });
// main → a → a node of a's own workflow → b
const roots = [
  run("main", {
    origin: "main",
    children: [
      run("a", {
        parentThread: "main",
        children: [run("a", { origin: "node", children: [run("b")] })],
      }),
    ],
  }),
];

it("finds the agent that started a nested one, and none for one the chat started", () => {
  expect(startingAgent(roots, "b")).toEqual({ id: "a", name: "Agent a" });
  expect(startingAgent(roots, "a")).toBeUndefined();
  expect(startingAgent(roots, "unknown")).toBeUndefined();
});

it("ends on a tree that loops", () => {
  const loop = [
    run("x", { origin: "node", parentThread: "y" }),
    run("y", { origin: "node", parentThread: "x" }),
  ];
  expect(startingAgent(loop, "x")).toBeUndefined();
});

let client: QueryClient;
let tree: ReactTestRenderer | undefined;
let threads: ReturnType<typeof useAgentThreads>;
function Probe({ chatId }: { chatId?: string }) {
  const current = useAgentThreads(chatId);
  useLayoutEffect(() => {
    threads = current;
  });
  return null;
}
const page = (chatId?: string) => (
  <QueryClientProvider client={client}>
    <Probe chatId={chatId} />
  </QueryClientProvider>
);
const path = () => threads.path.map(({ id }) => id);
const run1 = (action: () => void) =>
  act(async () => {
    action();
    await new Promise((resolve) => setTimeout(resolve, 0));
  });

beforeEach(async () => {
  client = createQueryClient();
  mockRuns.mockReset();
  mockRuns.mockResolvedValue({ allRootWorkflows: roots });
  await act(async () => {
    tree = create(page("chat"));
  });
});
afterEach(async () => {
  await act(async () => tree?.unmount());
  client.clear();
});

it("goes back through the rows it was opened by, without asking the server", async () => {
  await run1(() => threads.openThread({ id: "a", name: "A" }));
  await run1(() => threads.openThread({ id: "b", name: "B" }));
  expect(path()).toEqual(["a", "b"]);
  expect(threads.parent).toMatchObject({ id: "a", name: "A" });
  await run1(threads.back);
  expect(path()).toEqual(["a"]);
  await run1(threads.back);
  expect(path()).toEqual([]);
  expect(mockRuns).not.toHaveBeenCalled();
});

it("goes back to the agent that started one opened from a list, then to the chat", async () => {
  await run1(() => threads.openThread({ id: "b", name: "B" }, { listed: true }));
  await run1(() => {});
  expect(threads.parent).toEqual({ id: "a", name: "Agent a" });
  await run1(threads.back);
  await run1(() => {});
  expect(path()).toEqual(["a"]);
  expect(threads.parent).toBeUndefined();
  await run1(threads.back);
  expect(path()).toEqual([]);
});

it("goes back to the chat when the server does not say", async () => {
  mockRuns.mockRejectedValue(new Error("denied"));
  await run1(() => threads.openThread({ id: "b", name: "B" }, { listed: true }));
  await run1(threads.back);
  expect(path()).toEqual([]);
});

it("does not open the same thread twice on the way back", async () => {
  await run1(() => threads.openThread({ id: "a", name: "A" }));
  await run1(() => threads.openThread({ id: "b", name: "B" }));
  await run1(() => threads.openThread({ id: "a", name: "A" }));
  expect(path()).toEqual(["a"]);
});

it.each([
  ["another chat", "other"],
  ["no chat", undefined],
])("closes on leaving for %s, and stays closed on return", async (_, next) => {
  await run1(() => threads.openThread({ id: "a", name: "A" }));
  await act(async () => tree!.update(page(next)));
  expect(path()).toEqual([]);
  await act(async () => tree!.update(page("chat")));
  expect(path()).toEqual([]);
});
