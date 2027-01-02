import { afterEach, beforeEach, expect, it, jest } from "@jest/globals";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import { Platform, StyleSheet, Text } from "react-native";
import type { ChatState } from "@reliantlabs/sdk/client";
import { AgentRuns } from "../src/components/agent-runs";
import { ChatSheet } from "../src/components/chat-sheet";
import { ActiveSpawnRoster, SpawnActivityRow } from "../src/components/spawn-activity";

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

const openThread = jest.fn();
const agents = (count: number) =>
  Array.from({ length: count }, (_, i) => ({ id: `${i}`, name: `Agent ${i}`, status: "running" }));
let tree: ReactTestRenderer;
const render = (element: React.ReactElement) =>
  act(() => {
    if (tree) tree.update(element);
    else tree = create(element);
  });
const press = (label: string) =>
  act(() => tree.root.findAllByProps({ accessibilityLabel: label })[0].props.onPress());
const sheet = () => tree.root.findByType(ChatSheet).props;
const texts = () =>
  tree.root.findAllByType(Text).map((node) => [node.props.children].flat().join(""));

beforeEach(() => {
  tree = undefined as unknown as ReactTestRenderer;
  openThread.mockReset();
});
afterEach(() => {
  act(() => tree.unmount());
  jest.restoreAllMocks();
  jest.useRealTimers();
});

it("goes straight to the thread of the only agent working", () => {
  render(<ActiveSpawnRoster agents={agents(1)} active onOpen={openThread} />);
  press("1 agent working");
  expect(sheet().visible).toBe(false);
  expect(openThread.mock.calls).toEqual([[{ id: "0", name: "Agent 0" }, { listed: true }]]);
});

it("lists several agents, and opens the chosen one once the sheet has gone", () => {
  render(<ActiveSpawnRoster agents={agents(3)} active onOpen={openThread} />);
  const strip = tree.root.findAllByProps({ accessibilityLabel: "3 agents working" })[0];
  expect(StyleSheet.flatten(strip.props.style({ pressed: false }))).toMatchObject({
    minHeight: 44,
    width: "100%",
  });
  press("3 agents working");
  expect(sheet().visible).toBe(true);
  expect(openThread).not.toHaveBeenCalled();
  press("Agent 1, Running");
  expect(sheet().visible).toBe(false);
  expect(openThread).not.toHaveBeenCalled();
  act(() => sheet().onDismiss());
  expect(openThread.mock.calls).toEqual([[{ id: "1", name: "Agent 1" }, { listed: true }]]);
  act(() => sheet().onDismiss());
  expect(openThread).toHaveBeenCalledTimes(1);
});

// Android never reports that a sheet has gone.
it("opens the chosen agent at once on Android", () => {
  jest.replaceProperty(Platform, "OS", "android");
  render(<ActiveSpawnRoster agents={agents(2)} active onOpen={openThread} />);
  press("2 agents working");
  press("Agent 0, Running");
  expect(openThread).toHaveBeenCalledTimes(1);
});

it("says so when the last agent finishes under an open sheet, and shows no strip", () => {
  render(<ActiveSpawnRoster agents={agents(2)} active onOpen={openThread} />);
  press("2 agents working");
  render(<ActiveSpawnRoster agents={[]} active onOpen={openThread} />);
  expect(texts()).toContain("No agents are working now.");
  expect(texts().some((text) => /^\d+ agents? working$/.test(text))).toBe(false);
});

it("shows a running child with elapsed time and freezes on terminal replay", () => {
  jest.useFakeTimers().setSystemTime(new Date("2026-01-01T00:01:10Z"));
  const spawn = { name: "Research", status: "running", startedAt: "2026-01-01T00:00:00Z" };
  render(<SpawnActivityRow active spawn={spawn} />);
  expect(texts()).toContain("Running · 1:10");
  render(
    <SpawnActivityRow
      active
      spawn={{ ...spawn, status: "completed", completedAt: "2026-01-01T00:00:45Z" }}
    />,
  );
  expect(texts()).toContain("Completed · 0:45");
});

it("opens from its row only once the agent has a thread", () => {
  render(
    <SpawnActivityRow active spawn={{ name: "Research", status: "pending" }} onOpen={openThread} />,
  );
  const row = (label: string) => tree.root.findAllByProps({ accessibilityLabel: label })[0].props;
  expect(row("Research, Starting")).toMatchObject({ onPress: undefined });
  render(
    <SpawnActivityRow
      active
      spawn={{ id: "child", name: "Research", status: "failed" }}
      onOpen={openThread}
    />,
  );
  expect(row("Research, Stopped on an error").accessibilityRole).toBe("button");
  press("Research, Stopped on an error");
  expect(openThread).toHaveBeenCalledWith({ id: "child", name: "Research" });
});

const thread = (id: string, over: object) => ({
  chat_id: "chat",
  thread: id,
  origin: "spawn",
  thread_title: id,
  status: "running",
  ...over,
});
const session = (threads: object[], syncPending = false) => {
  const state = {
    chatId: "chat",
    threads,
    workflowStatus: {},
    syncPending,
  } as unknown as ChatState;
  return {
    chatId: "chat",
    subscribe: () => () => {},
    getState: () => state,
    getConnectionStatus: () => "connected",
  } as unknown as Parameters<typeof AgentRuns>[0]["session"];
};

it("lists every agent the chat started, ended ones too, and no other thread", () => {
  render(
    <AgentRuns
      runPaused={false}
      onOpen={openThread}
      session={session([
        thread("main", { origin: "main" }),
        thread("works", {}),
        thread("done", { status: "completed" }),
        thread("stopped", { status: "cancelled" }),
        thread("foreign", { chat_id: "other" }),
      ])}
    />,
  );
  expect(tree.root.findAllByType(SpawnActivityRow).map((row) => row.props.spawn.id)).toEqual([
    "works",
    "done",
    "stopped",
  ]);
  press("stopped, Cancelled");
  expect(openThread).toHaveBeenCalledWith({ id: "stopped", name: "stopped" }, { listed: true });
});

it("shows agents of a paused chat as paused, and a chat without any plainly", () => {
  render(<AgentRuns runPaused onOpen={openThread} session={session([thread("works", {})])} />);
  expect(texts()).toContain("Paused");
  render(<AgentRuns runPaused={false} onOpen={openThread} session={session([])} />);
  expect(texts()).toEqual(["This chat hasn’t started any agents."]);
});
