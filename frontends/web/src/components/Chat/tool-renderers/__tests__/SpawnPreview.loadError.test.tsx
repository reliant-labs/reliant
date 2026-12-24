/**
 * The spawn card's preview reads the child thread when it opens. A read that
 * failed is its own state: not "Starting…", which says the agent has written
 * nothing yet, and not a blank card.
 *
 * Real renderer and real thread read against the app's query client; only the
 * network call is stubbed.
 */

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Message } from "../../../../api/client";
import {
  ContentBlockType,
  MessageRole,
  StreamingState,
  WorkflowState,
  WorkflowStopReason,
} from "../../../../gen/reliant/v1/chat_pb";
import { setTransport } from "../../../../lib/connect";
import { queryClient } from "../../../../lib/query-client";
import { mockTransport } from "../../../../lib/test-utils";
import { clearAllMessagesCache } from "../../../../hooks/message-queries";
import { SpawnToolRenderer } from "../SpawnToolRenderer";
import type { ToolRenderContext } from "../types";

const { listMessagesMock, child } = vi.hoisted(() => ({
  listMessagesMock: vi.fn(),
  child: { state: 0, stopReason: 0 },
}));

vi.mock("../../../../hooks/useWorkflowExecutions", () => ({
  useWorkflowExecutions: () => ({ allWorkflows: [{ id: CHILD, ...child, children: [] }] }),
}));
vi.mock("../../../../store/chatStoreHooks", () => ({
  useToolResultsByCallId: () => ({}),
}));

const CHAT = "chat-spawn-error";
const CHILD = "child-thread-1";

const ctx = {
  toolName: "spawn",
  toolCallId: "toolu_spawn",
  childWorkflowId: CHILD,
  input: { title: "audit" },
  chatId: CHAT,
  isExpanded: true,
  isCompleted: true,
  isExecuting: false,
  isPreparing: false,
  hasFailed: false,
} as ToolRenderContext;

function page(messages: Message[]) {
  return { messages, total: messages.length, hasMore: false, oldestSeq: 0 };
}

const written = {
  id: "m1",
  chatId: CHAT,
  role: MessageRole.ASSISTANT,
  contentBlocks: [{ id: "m1-b", index: 0, type: ContentBlockType.TEXT, content: "Reading the code" }],
  createdAt: "2026-12-23T12:00:00.000Z",
  updatedAt: "2026-12-23T12:00:00.000Z",
  streamingState: StreamingState.COMPLETE,
  seq: 1n,
  thread: CHILD,
  sequenceNumber: 0n,
  attachments: [],
} as unknown as Message;

async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

/** Past every automatic retry of a read that keeps failing. */
const RETRIES_SPENT_MS = 30_000;

const timedOut = () => Promise.reject(new ConnectError("the operation timed out", Code.DeadlineExceeded));
const ERROR_TEXT = "Couldn't load this agent's activity.";

function open() {
  render(
    <QueryClientProvider client={queryClient}>
      <SpawnToolRenderer ctx={ctx} />
    </QueryClientProvider>,
  );
}

beforeEach(() => {
  vi.useFakeTimers();
  child.state = WorkflowState.ACTIVE;
  child.stopReason = WorkflowStopReason.UNSPECIFIED;
  clearAllMessagesCache();
  listMessagesMock.mockReset();
  setTransport(mockTransport({ "ChatService.ListMessages": (req: unknown) => listMessagesMock(req) }));
});

afterEach(() => {
  cleanup();
  clearAllMessagesCache();
  vi.useRealTimers();
  setTransport(null);
});

describe("SpawnPreview when its child thread can't be loaded", () => {
  it.each([
    ["running", WorkflowState.ACTIVE, WorkflowStopReason.UNSPECIFIED],
    ["finished", WorkflowState.STOPPED, WorkflowStopReason.COMPLETED],
  ])("says so for a %s agent, and loads it on Try again", async (_name, state, stopReason) => {
    child.state = state;
    child.stopReason = stopReason;
    listMessagesMock.mockImplementation(timedOut);
    open();
    await advance(RETRIES_SPENT_MS);

    expect(screen.queryByText("Starting…")).not.toBeInTheDocument();
    expect(screen.getByText(ERROR_TEXT)).toBeInTheDocument();

    let answer!: (value: ReturnType<typeof page>) => void;
    listMessagesMock.mockImplementation(() => new Promise((resolve) => { answer = resolve; }));
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    await advance(100);
    expect(screen.getByRole("button", { name: "Try again" })).toBeDisabled();

    await act(async () => answer(page([written])));
    await advance(100);
    expect(screen.getByText("Reading the code")).toBeInTheDocument();
    expect(screen.queryByText(ERROR_TEXT)).not.toBeInTheDocument();
  });

  it("shows loading, not the error, while the first read runs", async () => {
    listMessagesMock.mockImplementation(() => new Promise(() => {}));
    open();
    await advance(1000);

    expect(screen.getByText("Loading agent activity…")).toBeInTheDocument();
    expect(screen.queryByText(ERROR_TEXT)).not.toBeInTheDocument();
  });

  it("keeps Starting… for an agent that has written nothing yet", async () => {
    listMessagesMock.mockResolvedValue(page([]));
    open();
    await advance(1000);

    expect(screen.getByText("Starting…")).toBeInTheDocument();
    expect(screen.queryByText(ERROR_TEXT)).not.toBeInTheDocument();
  });
});
