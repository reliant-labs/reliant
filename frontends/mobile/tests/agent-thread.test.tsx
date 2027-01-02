import { create as createMessage } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { FlatList, Text } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { Action } from "../src/components/action";
import { AgentThread } from "../src/components/agent-thread";
import { MessageActions } from "../src/components/message-actions";
import { SpawnActivityRow } from "../src/components/spawn-activity";
import { WorkActivityFold } from "../src/components/work-activity";
import {
  ChatSchema,
  ContentBlockType,
  DisplayStyle,
  MessageRole,
  MessageSchema,
  ToolCallStatus,
  WorkflowState,
  WorkflowStopReason,
} from "../src/gen/reliant/v1/chat_pb";

const mockList = jest.fn<(request: unknown) => Promise<unknown>>();
jest.mock("../src/lib/chats", () => ({
  chats: { listMessages: (request: unknown) => mockList(request) },
}));
let mockLargeText = false;
jest.mock("../src/lib/large-text", () => ({ useLargeText: () => mockLargeText }));
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({}) }));
jest.mock("expo-clipboard", () => ({ setStringAsync: async () => true }));
jest.mock("@tanstack/react-query", () => ({ useQuery: () => ({ data: undefined }) }));

type Block = Record<string, unknown>;
const text = (content: string): Block => ({ type: ContentBlockType.TEXT, content });
const call = (toolCallId: string, toolName: string, over: Block = {}): Block => ({
  type: ContentBlockType.TOOL_CALL,
  id: `block-${toolCallId}`,
  toolCallId,
  toolName,
  toolCallStatus: ToolCallStatus.COMPLETED,
  ...over,
});
const message = (seq: number, blocks: Block[], over: Record<string, unknown> = {}) =>
  createMessage(MessageSchema, {
    id: `m${seq}`,
    chatId: "chat",
    thread: "agent",
    seq: BigInt(seq),
    role: MessageRole.ASSISTANT,
    createdAt: new Date(seq * 1000).toISOString(),
    contentBlocks: blocks as never,
    ...over,
  });
const page = (messages: unknown[], hasMore = false) => ({ messages, hasMore, oldestSeq: 1n });
const agentRow = (over: object = {}) => ({
  chat_id: "chat",
  thread: "agent",
  origin: "spawn",
  thread_title: "Research",
  status: "running",
  current_activity: "V2_CallLLM",
  ...over,
});
const freshState = () => ({
  chatId: "chat",
  messages: [] as unknown[],
  streaming: {} as Record<string, unknown>,
  threads: [agentRow()] as object[],
  workflowStatus: {},
  toolCalls: new Map(),
  toolResults: {},
  pendingQuestions: [],
  asyncQuestions: [],
  syncPending: false,
});
let state = freshState();
let connection: string;
const reconnect = jest.fn();
const listeners = new Set<() => void>();
const session = {
  chatId: "chat",
  getState: () => state,
  getConnectionStatus: () => connection,
  getError: () => undefined,
  canReconnect: () => true,
  reconnect,
  fetchContentBlockBodies: jest.fn(),
  subscribe(listener: () => void) {
    listeners.add(listener);
    return () => listeners.delete(listener);
  },
} as unknown as Parameters<typeof AgentThread>[0]["session"];
const stream = (partial: Partial<typeof state>) =>
  act(async () => {
    state = { ...state, ...partial };
    for (const listener of [...listeners]) listener();
  });

const back = jest.fn();
const openThread = jest.fn();
type Props = Parameters<typeof AgentThread>[0];
const screen = (props: Partial<Props> = {}) => (
  <AgentThread
    agent={{ id: "agent", name: "Tapped name" }}
    chat={createMessage(ChatSchema, { id: "chat" })}
    session={session}
    readOnly={false}
    verified
    unavailable={false}
    active
    preservePositionOnResize={false}
    onBack={back}
    onOpenThread={openThread}
    {...props}
  />
);
let tree: ReactTestRenderer;
const open = async (props?: Partial<Props>) => {
  await act(async () => {
    tree = create(screen(props));
  });
};
const texts = () =>
  tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join(""));
const action = (label: string) =>
  tree.root.findAllByType(Action).find((node) => node.props.label === label);

beforeEach(() => {
  state = freshState();
  connection = "connected";
  mockLargeText = false;
  mockList.mockReset();
  mockList.mockResolvedValue(page([]));
});
afterEach(async () => {
  await act(async () => tree.unmount());
  listeners.clear();
  for (const mock of [back, openThread, reconnect]) mock.mockReset();
});

it("names the agent and its state, and goes back by name", async () => {
  await open({ parent: { id: "above", name: "Planner" } });
  expect(texts()).toEqual(expect.arrayContaining(["Research", "Running · Started by Planner"]));
  await act(async () =>
    tree.root.findAllByProps({ accessibilityLabel: "Back to Planner" })[0].props.onPress(),
  );
  expect(back).toHaveBeenCalledTimes(1);
  await act(async () => tree.update(screen()));
  expect(tree.root.findAllByProps({ accessibilityLabel: "Back to the chat" })).not.toHaveLength(0);
  expect(texts()).toContain("Running");
});

it("shows the thread as the chat would: folds, Markdown, copy, and no branch", async () => {
  mockList.mockResolvedValue(
    page([
      message(1, [text("secret prompt")], { displayStyle: DisplayStyle.HIDDEN }),
      message(2, [call("read", "view")]),
      message(3, [text("**Found** it.")]),
    ]),
  );
  await open();
  expect(tree.root.findAllByType(WorkActivityFold)).toHaveLength(1);
  expect(texts().join("\n")).not.toContain("secret prompt");
  const actions = tree.root.findByType(MessageActions).props;
  expect(actions.text).toBe("**Found** it.");
  expect(actions.onBranch).toBeUndefined();
});

it("adds what arrives live, and nothing said elsewhere in the chat", async () => {
  await open();
  await stream({
    messages: [
      message(4, [text("Mine")]),
      message(5, [text("Main")], { thread: "chat" }),
      message(6, [text("Sibling")], { thread: "other" }),
    ],
    streaming: {
      agent: message(7, [text("Typing")]),
      chat: message(8, [text("Main typing")], { thread: "chat" }),
    },
  });
  expect(tree.root.findByType(FlatList).props.data.map((row: any) => row.body)).toEqual([
    "Mine",
    "Typing",
  ]);
});

it("keeps an agent this one started as a row that opens it", async () => {
  state.threads = [agentRow(), agentRow({ thread: "nested", thread_title: "Nested" })];
  mockList.mockResolvedValue(
    page([
      message(2, [call("s", "spawn", { childWorkflowId: "nested", input: '{"title":"Nested"}' })]),
    ]),
  );
  await open();
  const row = tree.root.findByType(SpawnActivityRow);
  expect(row.props.spawn).toMatchObject({ id: "nested", name: "Nested" });
  await act(async () =>
    row.findAll((node) => node.props.accessibilityRole === "button")[0].props.onPress(),
  );
  expect(openThread).toHaveBeenCalledWith({ id: "nested", name: "Nested" });
});

it.each([
  ["running", "This agent is starting. What it writes will appear here."],
  ["completed", "This agent ended without writing anything."],
  ["paused", "This agent was paused before it wrote anything."],
])("explains an empty thread while %s", async (status, said) => {
  state.threads = [agentRow({ status })];
  await open();
  expect(texts()).toContain(said);
});

it("does not call an agent of a paused chat running", async () => {
  mockList.mockResolvedValue(page([message(2, [text("So far")])]));
  await open({
    chat: createMessage(ChatSchema, {
      id: "chat",
      workflowState: WorkflowState.STOPPED,
      workflowStopReason: WorkflowStopReason.PAUSED,
    }),
  });
  expect(texts()).toContain("Paused");
  expect(texts()).not.toContain("Thinking");
});

it("loads, fails, and loads again on retry", async () => {
  let fail!: (error: Error) => void;
  mockList.mockReturnValueOnce(new Promise((_, reject) => (fail = reject)));
  await open();
  expect(texts()).toContain("Loading messages…");
  await act(async () => fail(new Error("offline")));
  expect(texts()).toContain("Couldn’t load this agent’s messages.");
  mockList.mockResolvedValueOnce(page([message(2, [text("Here")])]));
  await act(async () => action("Try again")!.props.onPress());
  expect(tree.root.findByType(FlatList).props.data).toHaveLength(1);
});

it("keeps what it has while offline, and offers to reconnect", async () => {
  mockList.mockResolvedValue(page([message(2, [text("Here")])]));
  await open();
  connection = "error";
  await stream({});
  expect(texts()).toContain("Reconnecting to chat…");
  expect(tree.root.findByType(FlatList).props.data).toHaveLength(1);
  await act(async () => action("Retry connection")!.props.onPress());
  expect(reconnect).toHaveBeenCalledTimes(1);
});

it("offers a failed older page again, and does not retry it by scrolling", async () => {
  mockList.mockResolvedValueOnce(page([message(9, [text("Here")])], true));
  await open();
  mockList.mockRejectedValueOnce(new Error("offline"));
  await act(async () => action("Load older messages")!.props.onPress());
  expect(texts()).toContain("Couldn’t load older messages.");
  await act(async () => tree.root.findByType(FlatList).props.onStartReached());
  expect(mockList).toHaveBeenCalledTimes(2);
  await act(async () => action("Try again")!.props.onPress());
  expect(mockList).toHaveBeenCalledTimes(3);
});

it("shows nothing of a thread that is no longer available", async () => {
  mockList.mockRejectedValueOnce(new ConnectError("gone", Code.NotFound));
  await open();
  expect(texts()).toContain("This agent’s thread is no longer available.");
  expect(tree.root.findAllByType(FlatList)).toHaveLength(0);
  mockList.mockResolvedValue(page([message(2, [text("Here")])]));
  await act(async () => tree.update(screen({ agent: { id: "b", name: "B" }, unavailable: true })));
  expect(texts()).toContain("This agent’s thread is no longer available.");
  expect(tree.root.findAllByType(FlatList)).toHaveLength(0);
});

it("says how to steer the agent to its owner only, and gives others no tool details", async () => {
  mockList.mockResolvedValue(page([message(2, [call("read", "view")]), message(3, [text("Hi")])]));
  await open();
  const steer = "Read-only for now. To steer this agent, message the main agent.";
  expect(texts()).toContain(steer);
  expect(tree.root.findByType(WorkActivityFold).props.fetchBodies).toBeDefined();
  await act(async () => tree.update(screen({ readOnly: true })));
  expect(texts()).not.toContain(steer);
  expect(tree.root.findByType(WorkActivityFold).props.fetchBodies).toBeUndefined();
  const shared = createMessage(ChatSchema, { id: "chat", viewerAccess: true });
  await act(async () => tree.update(screen({ chat: shared })));
  expect(texts()).not.toContain(steer);
  expect(tree.root.findByType(FlatList).props.data.map((row: any) => row.body)).toEqual(["Hi"]);
});

it("scrolls the note with the messages at large text, so it does not cover them", async () => {
  mockList.mockResolvedValue(page([message(3, [text("Hi")])]));
  const notes = (root: { findAllByType: typeof tree.root.findAllByType }) =>
    root
      .findAllByType(Text)
      .filter((node) => `${node.props.children}`.startsWith("Read-only for now"));
  await open();
  expect(notes(tree.root)).toHaveLength(1);
  expect(notes(tree.root.findByType(FlatList))).toHaveLength(0);
  mockLargeText = true;
  await act(async () => tree.update(screen()));
  expect(notes(tree.root)).toHaveLength(1);
  expect(notes(tree.root.findByType(FlatList))).toHaveLength(1);
  // Above the messages: below them, it is all that shows when a thread opens.
  const [note] = notes(tree.root);
  const shown = tree.root.findAll((node) => node === note || node.type === MessageActions);
  expect(shown.map((node) => node === note)).toEqual([true, false]);
});
