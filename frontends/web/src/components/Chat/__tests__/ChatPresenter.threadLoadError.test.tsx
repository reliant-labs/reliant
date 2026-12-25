/**
 * A side (sub-agent) thread's history is a read of its own. When that read
 * fails the thread view says so and offers another try. It never claims the
 * thread is empty, and never stands the main chat's messages in for it.
 *
 * Runs the real timeline, which decides what an unloaded thread looks like,
 * and the real thread read against the app's query client; only the network
 * call, the message row and the virtualizer's measuring are stubbed.
 */

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactElement } from "react";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { setTransport } from "../../../lib/connect";
import { queryClient } from "../../../lib/query-client";
import { mockTransport } from "../../../lib/test-utils";
import { CATCH_UP_SHOW_DELAY_MS } from "../../../lib/timelineCatchUp";
import { clearAllMessagesCache } from "../../../hooks/message-queries";
import { useChatStore } from "../../../store/chatStore";
import { ContentBlockType, MessageRole, StreamingState } from "../../../types/chat";
import type { Message } from "../../../types/chat";
import type { WorkflowExecution } from "../ExecutionSidebar/types";
import { ChatPresenter } from "../ChatPresenter";

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

const { listMessagesMock } = vi.hoisted(() => ({ listMessagesMock: vi.fn() }));

vi.mock("../ChatInputWrapper", () => ({ ChatInputWrapper: () => null }));
vi.mock("../ChatThinkingIndicator", () => ({ ChatThinkingIndicator: () => null }));
vi.mock("../PermissionsPanel", () => ({ PermissionsPanel: () => null }));
vi.mock("../ChatHeader", () => ({ ChatHeader: () => null }));
vi.mock("../ResumeDaemonPill", () => ({ ResumeDaemonPill: () => null }));
vi.mock("../OomKillBanner", () => ({ OomKillBanner: () => null }));
vi.mock("../DiskPressureBanner", () => ({ DiskPressureBanner: () => null }));
vi.mock("../MachineHealthBanner", () => ({ MachineHealthBanner: () => null }));
vi.mock("../WaitingNote", () => ({ WaitingNote: () => null }));
vi.mock("../BackgroundWorkPill", () => ({ BackgroundWorkPill: () => null }));
vi.mock("../QueuedMessages", () => ({ QueuedMessages: () => null }));
vi.mock("../../workflow/WorkflowViewerPanel", () => ({ WorkflowViewerPanel: () => null }));
vi.mock("../../../hooks/queued-agent-messages", () => ({
  useQueuedAgentMessages: () => ({ messages: [], refresh: vi.fn(), forget: vi.fn() }),
}));
vi.mock("../../../hooks/question-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/question-queries")>("../../../hooks/question-queries");
  return { ...actual, usePendingQuestions: () => ({ data: { questions: [] } }) };
});
vi.mock("../../../hooks/chat-queries", async () => {
  const actual = await vi.importActual<typeof import("../../../hooks/chat-queries")>("../../../hooks/chat-queries");
  return { ...actual, useChat: () => ({ data: undefined }) };
});
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: [], isLoading: false }),
}));

vi.mock("../ChatMessage", () => ({
  ChatMessage: ({ message }: { message: Message }) => <div data-testid={`msg-${message.id}`} />,
}));
vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: (options: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: options.count }, (_, index) => ({ index, key: index, start: 0, end: 0, size: 0, lane: 0 })),
    getTotalSize: () => 0,
    measureElement: () => {},
    containerRef: () => {},
    scrollToIndex: () => {},
    scrollToEnd: () => {},
  }),
}));

const CHAT = "chat-1";
const THREAD = "spawn-1";

function message(id: string, thread: string, seq: number): Message {
  return {
    id,
    chatId: CHAT,
    seq: BigInt(seq),
    thread,
    role: MessageRole.ASSISTANT,
    streamingState: StreamingState.COMPLETE,
    contentBlocks: [{ id: `${id}-text`, index: 0, type: ContentBlockType.TEXT, content: id }],
    createdAt: "2026-12-23T12:00:00.000Z",
    updatedAt: "2026-12-23T12:00:00.000Z",
    sequenceNumber: BigInt(seq),
  } as Message;
}

function execution(id: string, extra: Partial<WorkflowExecution> = {}): WorkflowExecution {
  return {
    id,
    workflowName: "builtin://agent",
    thread: id,
    status: "completed",
    createdAt: 0,
    messageCount: 0,
    children: [],
    steps: [],
    ...extra,
  };
}

const chatMessages = [message("main-1", CHAT, 1)];
const executions = execution(CHAT, {
  origin: "main",
  children: [execution(THREAD, { parentId: CHAT, parentThread: CHAT, origin: "spawn", threadTitle: "audit" })],
});

function page(messages: Message[]) {
  return { messages, total: messages.length, hasMore: false, oldestSeq: 0 };
}

function presenter(selectedThreadId: string | null): ReactElement {
  return (
    <QueryClientProvider client={queryClient}>
      <SurfaceProvider surface="desktop">
        <ChatPresenter
          messages={chatMessages}
          approvals={[]}
          errorEvents={[]}
          infoEvents={[]}
          runOutputs={[]}
          chatId={CHAT}
          isChatBusy={false}
          pendingApprovals={[]}
          connectionStatus="connected"
          projectId="project-1"
          workflowExecution={executions}
          selectedThreadId={selectedThreadId}
          onSelectThread={vi.fn()}
          onSendMessage={vi.fn(async () => {})}
          onStopStreaming={vi.fn(async () => {})}
        />
      </SurfaceProvider>
    </QueryClientProvider>
  );
}

/** Advance fake time, letting query promises and their notifications land. */
async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

/** Past every automatic retry of a read that keeps failing. */
const RETRIES_SPENT_MS = 30_000;

const timedOut = () => Promise.reject(new ConnectError("the operation timed out", Code.DeadlineExceeded));
const loadError = () => screen.queryByRole("alert");
const tryAgain = () => screen.getByRole("button", { name: "Try again" });
const overlay = () => screen.queryByTestId("timeline-catchup-overlay");

beforeEach(() => {
  vi.useFakeTimers();
  listMessagesMock.mockReset();
  setTransport(mockTransport({ "ChatService.ListMessages": (req: unknown) => listMessagesMock(req) }));
  clearAllMessagesCache();
  useChatStore.setState({ chatSyncPendingId: null });
});

afterEach(() => {
  cleanup();
  clearAllMessagesCache();
  vi.useRealTimers();
  setTransport(null);
});

describe("ChatPresenter, a side thread whose history can't be loaded", () => {
  it("says so and offers another try, instead of calling the thread empty", async () => {
    listMessagesMock.mockImplementation(timedOut);
    render(presenter(THREAD));
    await advance(RETRIES_SPENT_MS);

    expect(screen.queryByText("No messages yet")).not.toBeInTheDocument();
    expect(screen.queryByTestId("msg-main-1")).not.toBeInTheDocument();
    expect(loadError()).toHaveTextContent("This thread couldn't be loaded.");
    expect(tryAgain()).toBeEnabled();
    expect(overlay()).not.toBeInTheDocument();
  });

  it("loads the thread on Try again, and keeps the error up until it has", async () => {
    listMessagesMock.mockImplementation(timedOut);
    render(presenter(THREAD));
    await advance(RETRIES_SPENT_MS);

    let answer!: (value: ReturnType<typeof page>) => void;
    listMessagesMock.mockImplementation(() => new Promise((resolve) => { answer = resolve; }));
    fireEvent.click(tryAgain());
    await advance(CATCH_UP_SHOW_DELAY_MS + 100);

    expect(loadError()).toBeInTheDocument();
    expect(tryAgain()).toBeDisabled();
    expect(screen.queryByText("No messages yet")).not.toBeInTheDocument();
    expect(overlay()).not.toBeInTheDocument();

    await act(async () => answer(page([message("sub-1", THREAD, 2)])));
    await advance(1000);

    expect(loadError()).not.toBeInTheDocument();
    expect(screen.getByTestId("msg-sub-1")).toBeInTheDocument();
  });

  it("offers another try again when that one fails too", async () => {
    listMessagesMock.mockImplementation(timedOut);
    render(presenter(THREAD));
    await advance(RETRIES_SPENT_MS);
    fireEvent.click(tryAgain());
    await advance(RETRIES_SPENT_MS);

    expect(loadError()).toBeInTheDocument();
    expect(tryAgain()).toBeEnabled();
  });

  it("leaves the main thread alone", async () => {
    listMessagesMock.mockImplementation(timedOut);
    const view = render(presenter(THREAD));
    await advance(RETRIES_SPENT_MS);
    view.rerender(presenter(null));
    await advance(1000);

    expect(loadError()).not.toBeInTheDocument();
    expect(screen.getByTestId("msg-main-1")).toBeInTheDocument();
  });
});

describe("ChatPresenter, a side thread that is loading or empty", () => {
  it("shows the loading overlay, and no error, while the read runs", async () => {
    listMessagesMock.mockImplementation(() => new Promise(() => {}));
    render(presenter(THREAD));
    await advance(CATCH_UP_SHOW_DELAY_MS + 100);

    expect(overlay()).toBeInTheDocument();
    expect(loadError()).not.toBeInTheDocument();
  });

  it("calls a loaded thread with no messages empty, with no error", async () => {
    listMessagesMock.mockResolvedValue(page([]));
    render(presenter(THREAD));
    await advance(1000);

    expect(screen.getByText("No messages yet")).toBeInTheDocument();
    expect(loadError()).not.toBeInTheDocument();
    expect(overlay()).not.toBeInTheDocument();
  });
});
