/**
 * What the timeline in view shows until it has caught up, keyed by the viewed
 * (chat, thread):
 *
 *  - a chat with a cached transcript: that transcript, readable, under a small
 *    "Catching up…" indicator, until the stream has delivered what changed (a
 *    snapshot, or a replay) and ended with chat_caught_up;
 *  - a chat with nothing cached: the "Loading conversation…" overlay;
 *  - a side (spawn) thread: that overlay, over the blurred, non-interactive
 *    previous thread, until its own thread-scoped history read lands.
 *
 * It waits before appearing, so a quick catch-up shows nothing, and it never
 * holds a caught-up timeline: the render that catches up makes the timeline
 * usable, and the overlay only fades out over it. A caught-up timeline —
 * streaming or not — never shows it.
 *
 * Driven through the real signals: chatStore.chatSyncPendingId, and the real
 * thread-messages query against the app's query client with only the network
 * call stubbed.
 */

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactElement } from "react";
import {
  caughtUpFrame,
  heartbeatFrame,
  scriptedServer,
} from "../../../../../../sdk/ts/src/test/scripted-server";
import { FIRST_FRAME_TIMEOUT_MS } from "@reliantlabs/sdk/client";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { setTransport } from "../../../lib/connect";
import { resetPageActivityForTests } from "../../../lib/pageActivity";
import { queryClient } from "../../../lib/query-client";
import { mockTransport } from "../../../lib/test-utils";
import { ChatContainer } from "../ChatContainer";
import { ChatPresenter } from "../ChatPresenter";
import type { Message } from "../../../api/client";
import { useChatStore } from "../../../store/chatStore";
import { useGlobalUpdatesStore } from "../../../store/globalUpdatesStore";
import {
  clearAllMessagesCache,
  DEFAULT_RECENT_MESSAGES,
  fanOutMessagesToThreadCaches,
  messageKeys,
} from "../../../hooks/message-queries";
import {
  CATCH_UP_EXIT_MS,
  CATCH_UP_SHOW_DELAY_MS,
} from "../../../lib/timelineCatchUp";
import { armChatOpen, beginChatOpen, resetChatOpen } from "../../../lib/chatOpenInteraction";
import { installRecordingTracer } from "../../../test/recordingTracer";

const { listMessagesMock, scrollTimelineToBottom } = vi.hoisted(() => ({
  listMessagesMock: vi.fn(),
  scrollTimelineToBottom: vi.fn(),
}));

vi.mock("../ChatInputWrapper", () => ({
  ChatInputWrapper: () => <div data-testid="chat-input" />,
}));
vi.mock("../ChatThinkingIndicator", () => ({ ChatThinkingIndicator: () => null }));
vi.mock("../ScrollToBottomButton", () => ({ ScrollToBottomButton: () => null }));
vi.mock("../PermissionsPanelWrapper", () => ({
  PermissionsPanelWrapper: ({ children }: { children?: React.ReactNode }) => (
    <>{children}</>
  ),
}));
vi.mock("../PermissionsPanel", () => ({ PermissionsPanel: () => null }));
vi.mock("../ChatHeader", () => ({ ChatHeader: () => <div data-testid="chat-header" /> }));
vi.mock("../ResumeDaemonPill", () => ({ ResumeDaemonPill: () => null }));
vi.mock("../OomKillBanner", () => ({ OomKillBanner: () => null }));
vi.mock("../DiskPressureBanner", () => ({ DiskPressureBanner: () => null }));
vi.mock("../MachineHealthBanner", () => ({ MachineHealthBanner: () => null }));
// The waiting band reads WaitService; these tests are not about it.
vi.mock("../WaitingNote", () => ({ WaitingNote: () => null }));
vi.mock("../BackgroundWorkPill", () => ({ BackgroundWorkPill: () => null }));

// ChatPresenter reads the chat's pending questions to tell whether the thread
// in view is waiting on the user; none is pending here.
vi.mock("../../../hooks/question-queries", async () => {
  const actual = await vi.importActual<
    typeof import("../../../hooks/question-queries")
  >("../../../hooks/question-queries");
  return { ...actual, usePendingQuestions: () => ({ data: { questions: [] } }) };
});
// A running chat reads its machine; none is needed here.
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useDaemonList: () => ({ data: [], isLoading: false }),
}));
vi.mock("../QueuedMessages", () => ({ QueuedMessages: () => null }));
vi.mock("../../../hooks/queued-agent-messages", () => ({
  useQueuedAgentMessages: () => ({ messages: [], refresh: vi.fn(), forget: vi.fn() }),
}));
// The real timeline hands the presenter its "jump to the end" callback, and
// opens threads (spawn card, pill, header selector) through onSelectThread.
vi.mock("../thread-views", () => ({
  InterleavedTimeline: ({
    messages,
    onResumeFollow,
    onSelectThread,
    onLoadOlderMessages,
    hasOlderMessages,
  }: {
    messages: { id: string }[];
    onResumeFollow?: (cb: () => void) => void;
    onSelectThread?: (threadId: string | null) => void;
    onLoadOlderMessages?: () => void;
    hasOlderMessages?: boolean;
  }) => {
    onResumeFollow?.(scrollTimelineToBottom);
    return (
      <div data-testid="timeline" data-ids={messages.map((m) => m.id).join(",")}>
        <button onClick={() => onSelectThread?.(SPAWN)}>open spawn</button>
        <button onClick={() => onSelectThread?.(OTHER_SPAWN)}>open other spawn</button>
        <button onClick={() => onSelectThread?.(null)}>open main</button>
        {onLoadOlderMessages && hasOlderMessages && (
          <button onClick={onLoadOlderMessages}>load older</button>
        )}
      </div>
    );
  },
}));
// The presenter reads the chat row; this suite needs none of it.
vi.mock("../../../hooks/chat-queries", async () => {
  const actual = await vi.importActual<
    typeof import("../../../hooks/chat-queries")
  >("../../../hooks/chat-queries");
  return { ...actual, useChat: () => ({ data: undefined }) };
});
vi.mock("../../workflow/WorkflowViewerPanel", () => ({
  WorkflowViewerPanel: () => null,
}));

const CHAT = "chat-1";
const OTHER_CHAT = "chat-2";
const SPAWN = "spawn-1";
const OTHER_SPAWN = "spawn-2";

const cached = [{ id: "m1" } as Message];

function threadMessage(threadId: string, id: string): Message {
  return { id, chatId: CHAT, thread: threadId } as Message;
}

function page(messages: Message[]) {
  return { messages, total: messages.length, hasMore: false, oldestSeq: 0 };
}

function deferred<T>() {
  let resolve!: (value: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

interface Props {
  /** The chat's own transcript has older pages, loaded through this. */
  loadOlderInChat?: () => void;
  messages?: Message[];
  busy?: boolean;
  surface?: "desktop" | "mobile";
}

function presenter({ messages = cached, busy = false, surface = "desktop", loadOlderInChat }: Props): ReactElement {
  return (
    <QueryClientProvider client={queryClient}>
      <SurfaceProvider surface={surface}>
        <ChatPresenter
          messages={messages}
          approvals={[]}
          errorEvents={[]}
          infoEvents={[]}
          runOutputs={[]}
          chatId={CHAT}
          isChatBusy={busy}
          pendingApprovals={[]}
          connectionStatus="connected"
          projectId="project-1"
          onSendMessage={vi.fn(async () => {})}
          onStopStreaming={vi.fn(async () => {})}
          onLoadOlderMessages={loadOlderInChat}
          hasOlderMessages={!!loadOlderInChat}
        />
      </SurfaceProvider>
    </QueryClientProvider>
  );
}

function setup(initial: Props = {}) {
  const view = render(presenter(initial));
  return { rerender: (next: Props) => view.rerender(presenter(next)) };
}

/** chat_caught_up outstanding (true) or arrived (false) for CHAT. */
function setChatSyncPending(pending: boolean) {
  act(() => {
    useChatStore.setState({ chatSyncPendingId: pending ? CHAT : null });
  });
}

/** Advance fake time, letting query promises and their notifications land. */
async function advance(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms);
  });
}

async function openThread(label: string) {
  fireEvent.click(screen.getByText(label));
  await advance(0);
}

function cacheThread(threadId: string, messages: Message[]) {
  queryClient.setQueryData(messageKeys.thread(CHAT, threadId, DEFAULT_RECENT_MESSAGES), {
    messages,
    hasMore: false,
    oldestSeq: 0,
  });
}

const overlay = () => screen.queryByTestId("timeline-catchup-overlay");
const indicator = () => screen.queryByTestId("timeline-catching-up");
const frame = () => screen.getByTestId("chat-messages");
const status = () => screen.getByTestId("timeline-catchup-status");
const shownIds = () => screen.getByTestId("timeline").getAttribute("data-ids");

/** The ListMessages request a thread view opens with. */
function threadRead(threadId: string) {
  return expect.objectContaining({ chatId: CHAT, threadId });
}

beforeEach(() => {
  vi.useFakeTimers();
  scrollTimelineToBottom.mockClear();
  listMessagesMock.mockReset();
  // A thread's history is ListMessages, answered at the transport by `listMessagesMock(request)`.
  setTransport(mockTransport({ "ChatService.ListMessages": (req: unknown) => listMessagesMock(req) }));
  clearAllMessagesCache();
  useChatStore.setState({ chatSyncPendingId: null });
});

afterEach(() => {
  cleanup();
  useGlobalUpdatesStore.getState().disconnect();
  resetPageActivityForTests();
  useChatStore.setState({ chatSyncPendingId: null });
  clearAllMessagesCache();
  vi.useRealTimers();
  setTransport(null);
});

describe("ChatPresenter timeline catch-up overlay — opening a chat", () => {
  it("shows nothing for a cached switch that catches up before the delay", async () => {
    setChatSyncPending(true);
    setup();

    await advance(CATCH_UP_SHOW_DELAY_MS - 50);
    setChatSyncPending(false);
    await advance(1000);

    expect(overlay()).not.toBeInTheDocument();
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(status()).toBeEmptyDOMElement();
  });

  it("keeps a cached transcript readable while it catches up, under a small indicator", async () => {
    setChatSyncPending(true);
    setup();
    expect(indicator()).not.toBeInTheDocument();

    await advance(CATCH_UP_SHOW_DELAY_MS);

    expect(indicator()).toBeInTheDocument();
    expect(indicator()).toHaveClass("pointer-events-none");
    expect(status()).toHaveTextContent("Catching up…");
    expect(overlay()).not.toBeInTheDocument();
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(screen.getByTestId("timeline").closest("[inert]")).toBeNull();
    expect(shownIds()).toBe("m1");
  });

  it("leaves the reader where they are when the catch-up continues what they were reading", async () => {
    setChatSyncPending(true);
    const { rerender } = setup();
    await advance(CATCH_UP_SHOW_DELAY_MS);

    rerender({ messages: [...cached, { id: "m2" } as Message] });
    setChatSyncPending(false);
    expect(indicator()).toHaveAttribute("data-leaving", "true");
    expect(status()).toBeEmptyDOMElement();
    await advance(CATCH_UP_EXIT_MS);

    expect(indicator()).not.toBeInTheDocument();
    expect(scrollTimelineToBottom).not.toHaveBeenCalled();
  });

  it("goes to the end when the snapshot replaced everything the reader had", async () => {
    setChatSyncPending(true);
    const { rerender } = setup();
    await advance(CATCH_UP_SHOW_DELAY_MS);

    rerender({ messages: [{ id: "m500" } as Message] });
    setChatSyncPending(false);

    expect(scrollTimelineToBottom).toHaveBeenCalledTimes(1);
  });

  it("shows only the indicator for a cold open with nothing to blur", async () => {
    setChatSyncPending(true);
    setup({ messages: [] });

    await advance(CATCH_UP_SHOW_DELAY_MS);

    expect(overlay()).toBeInTheDocument();
    expect(overlay()).not.toHaveClass("backdrop-blur-xs");
  });

  it("lifts the render it caught up in, fades out over the usable timeline, and lands at the bottom", async () => {
    setChatSyncPending(true);
    const { rerender } = setup({ messages: [] });
    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(overlay()).toBeInTheDocument();

    rerender({ messages: cached }); // the snapshot
    setChatSyncPending(false);
    // No hold: the timeline is usable at once, under an overlay that only fades.
    expect(overlay()).toHaveAttribute("data-leaving", "true");
    expect(overlay()).toHaveClass("pointer-events-none");
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(frame().querySelector("[inert]")).toBeNull();
    expect(status()).toBeEmptyDOMElement();
    expect(scrollTimelineToBottom).toHaveBeenCalledTimes(1);

    await advance(CATCH_UP_EXIT_MS);
    expect(overlay()).not.toBeInTheDocument();
    expect(scrollTimelineToBottom).toHaveBeenCalledTimes(1);
  });

  it("lifts even when it caught up just after appearing", async () => {
    setChatSyncPending(true);
    setup({ messages: [] });
    await advance(CATCH_UP_SHOW_DELAY_MS);

    await advance(10);
    setChatSyncPending(false);

    expect(frame().querySelector("[inert]")).toBeNull();
    expect(frame()).not.toHaveAttribute("aria-busy");
  });

  it("comes straight back, without a gap, when catch-up resumes while it fades", async () => {
    setChatSyncPending(true);
    setup({ messages: [] });
    await advance(CATCH_UP_SHOW_DELAY_MS);

    setChatSyncPending(false);
    await advance(CATCH_UP_EXIT_MS - 50);
    setChatSyncPending(true);

    expect(overlay()).toBeInTheDocument();
    expect(overlay()).not.toHaveAttribute("data-leaving");
    expect(frame()).toHaveAttribute("aria-busy", "true");
    await advance(1000);
    expect(overlay()).toBeInTheDocument();
  });

  it("never appears while a caught-up chat streams", async () => {
    const { rerender } = setup({ busy: true });

    // Tokens and tool events keep landing; the chat stays caught up.
    for (let i = 2; i < 12; i++) {
      rerender({ busy: true, messages: [...cached, { id: `m${i}` } as Message] });
      await advance(100);
    }

    expect(overlay()).not.toBeInTheDocument();
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(scrollTimelineToBottom).not.toHaveBeenCalled();
  });
});

describe("ChatPresenter timeline catch-up overlay — the chat.open it ends", () => {
  it("ends the open on the paint after catch-up, not after the overlay's fade", async () => {
    const tracer = installRecordingTracer();
    try {
      beginChatOpen(CHAT);
      armChatOpen(CHAT);
      setChatSyncPending(true);
      setup({ messages: [] });
      await advance(CATCH_UP_SHOW_DELAY_MS);

      setChatSyncPending(false);
      await advance(50); // the paint after the commit that caught up

      const open = tracer.spans.find((s) => s.name === "chat.open");
      expect(open?.ended).toBe(true);
      expect(open?.attributes).toMatchObject({
        "interaction.outcome": "ok",
        "chat.overlay_shown": true,
      });
      // Usable while the overlay is still fading out over it.
      expect(overlay()).toHaveAttribute("data-leaving", "true");
    } finally {
      act(() => resetChatOpen());
      tracer.uninstall();
    }
  });
});

describe("Mobile chat open through ChatContainer", () => {
  let server: ReturnType<typeof scriptedServer>;
  let tracer: ReturnType<typeof installRecordingTracer>;
  const beginOpen = (chatId: string) => beginChatOpen(chatId, {}, "mobile_route");
  const span = (chatId: string) => tracer.spans.find((s) => s.name === "chat.open" && s.attributes["chat.id"] === chatId);
  const openChat = (chatId: string) => (
    <QueryClientProvider client={queryClient}>
      <SurfaceProvider surface="mobile">
        <ChatContainer tabId={chatId} hideHeader />
      </SurfaceProvider>
    </QueryClientProvider>
  );

  beforeEach(() => {
    server = scriptedServer({ ListApprovalsByChat: () => ({}), ListWorkflowExecutions: () => ({}) });
    setTransport(server.transport);
    useGlobalUpdatesStore.setState({ connectionStatus: "disconnected", lastSequence: 0 });
    useChatStore.setState({ hasLoaded: false });
    tracer = installRecordingTracer();
  });

  afterEach(() => {
    act(() => resetChatOpen());
    tracer.uninstall();
  });

  it("waits for the cold chat's caught_up even when the user feed has not started", async () => {
    beginOpen(CHAT);
    render(openChat(CHAT));
    await advance(CATCH_UP_SHOW_DELAY_MS);

    expect(useGlobalUpdatesStore.getState().connectionStatus).toBe("disconnected");
    expect(frame()).toHaveAttribute("aria-busy", "true");
    expect(span(CHAT)?.ended).toBe(false);

    // A first frame proves the connection is live, not that replay is done.
    server.chatStreams()[0].push(heartbeatFrame());
    await advance(50);
    expect(frame()).toHaveAttribute("aria-busy", "true");
    expect(span(CHAT)?.ended).toBe(false);

    server.chatStreams()[0].push(caughtUpFrame(0));
    await advance(0);
    await advance(50);
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(span(CHAT)?.attributes["interaction.outcome"]).toBe("ok");
  });

  it("stops covering the transcript when the chat's first frame times out, even with a healthy user feed", async () => {
    useGlobalUpdatesStore.setState({ connectionStatus: "connected" });
    beginOpen(CHAT);
    render(openChat(CHAT));
    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(frame()).toHaveAttribute("aria-busy", "true");

    await advance(FIRST_FRAME_TIMEOUT_MS - CATCH_UP_SHOW_DELAY_MS);
    await advance(50);
    expect(useGlobalUpdatesStore.getState().connectionStatus).toBe("connected");
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(span(CHAT)?.attributes).toMatchObject({
      "interaction.outcome": "error",
      "chat.open.error": "disconnected",
    });

    // The existing reconnect still runs, and only caught_up clears pending sync.
    await advance(2_000);
    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(frame()).toHaveAttribute("aria-busy", "true");
    server.chatStreams()[1].push(caughtUpFrame(0));
    await advance(0);
    expect(frame()).not.toHaveAttribute("aria-busy");
  });

  it("does not apply a superseded chat's status or a late frame to the next chat", async () => {
    useGlobalUpdatesStore.setState({ connectionStatus: "connected" });
    beginOpen(CHAT);
    const view = render(openChat(CHAT));
    await advance(0);
    // End the first connection cleanly to enter backoff without triggering
    // the telemetry error callback or changing the user feed's connection.
    server.chatStreams()[0].end();
    await advance(0);
    await advance(2_000);
    const oldRetry = server.chatStreams()[1];
    expect(oldRetry?.request).toMatchObject({ chatId: CHAT });

    // Queue a frame on the old connection, then switch before it is consumed.
    // The old retry is superseded even if the new chat is still in backoff.
    act(() => {
      oldRetry.push(caughtUpFrame(100));
      beginOpen(OTHER_CHAT);
    });
    view.rerender(openChat(OTHER_CHAT));
    await advance(CATCH_UP_SHOW_DELAY_MS);

    expect(oldRetry.signal?.aborted).toBe(true);
    expect(useGlobalUpdatesStore.getState().chatConnectionStatus).toBe("disconnected");
    expect(useChatStore.getState().chatSyncPendingId).toBe(OTHER_CHAT);
    expect(frame()).not.toHaveAttribute("aria-busy");

    await advance(3_000);
    expect(server.chatStreams().at(-1)?.request).toMatchObject({ chatId: OTHER_CHAT, sinceSeq: 0n });
    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(frame()).toHaveAttribute("aria-busy", "true");
  });
});

describe("ChatPresenter timeline catch-up overlay — opening a spawn thread", () => {
  it("covers the previous thread after the delay while the spawn's history loads, and lifts when it lands", async () => {
    const response = deferred<ReturnType<typeof page>>();
    listMessagesMock.mockReturnValueOnce(response.promise);
    setup();

    await openThread("open spawn");
    expect(listMessagesMock).toHaveBeenCalledWith(threadRead(SPAWN));
    // Bounded: a whole sub-agent thread can outlast the RPC's deadline.
    expect(listMessagesMock.mock.calls.at(-1)?.[0].recent).toBe(DEFAULT_RECENT_MESSAGES);
    expect(overlay()).not.toBeInTheDocument();

    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(overlay()).toBeInTheDocument();
    // What is under it is the main thread, blurred and out of reach.
    expect(overlay()).toHaveClass("backdrop-blur-xs");
    expect(shownIds()).toBe("m1");
    expect(screen.getByTestId("timeline").closest("[inert]")).not.toBeNull();
    expect(frame()).toHaveAttribute("aria-busy", "true");
    expect(status()).toHaveTextContent("Loading conversation…");

    await act(async () => {
      response.resolve(page([threadMessage(SPAWN, "s1"), threadMessage(SPAWN, "s2")]));
    });
    await advance(CATCH_UP_EXIT_MS);

    expect(overlay()).not.toBeInTheDocument();
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(shownIds()).toBe("s1,s2");
    expect(scrollTimelineToBottom).toHaveBeenCalledTimes(1);
  });

  it("scrolls back in the spawn's own history, and never in the chat's under the overlay", async () => {
    const response = deferred<object>();
    listMessagesMock.mockReturnValueOnce(response.promise);
    const loadOlderInChat = vi.fn();
    setup({ loadOlderInChat });
    expect(screen.getByText("load older")).toBeInTheDocument();

    await openThread("open spawn");
    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(overlay()).toBeInTheDocument();
    expect(screen.queryByText("load older")).not.toBeInTheDocument();

    await act(async () => {
      response.resolve({ messages: [threadMessage(SPAWN, "s9")], hasMore: true, oldestSeq: 90n });
    });
    await advance(CATCH_UP_EXIT_MS);
    listMessagesMock.mockResolvedValueOnce({ messages: [threadMessage(SPAWN, "s8")], hasMore: false, oldestSeq: 80n });
    fireEvent.click(screen.getByText("load older"));
    await advance(0);

    expect(listMessagesMock).toHaveBeenLastCalledWith(
      expect.objectContaining({ chatId: CHAT, threadId: SPAWN, beforeSeq: 90n }),
    );
    expect(shownIds()).toBe("s8,s9");
    expect(screen.queryByText("load older")).not.toBeInTheDocument();
    expect(loadOlderInChat).not.toHaveBeenCalled();
  });

  it("shows nothing for a spawn whose history loads before the delay", async () => {
    const response = deferred<ReturnType<typeof page>>();
    listMessagesMock.mockReturnValueOnce(response.promise);
    setup();

    await openThread("open spawn");
    await advance(CATCH_UP_SHOW_DELAY_MS - 50);
    await act(async () => {
      response.resolve(page([threadMessage(SPAWN, "s1")]));
    });
    await advance(1000);

    expect(overlay()).not.toBeInTheDocument();
    expect(shownIds()).toBe("s1");
  });

  it("shows nothing for a cached spawn, and fetches nothing", async () => {
    cacheThread(SPAWN, [threadMessage(SPAWN, "s1")]);
    setup();

    await openThread("open spawn");
    await advance(1000);

    expect(overlay()).not.toBeInTheDocument();
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(listMessagesMock).not.toHaveBeenCalled();
    expect(shownIds()).toBe("s1");
  });

  it("shows nothing switching back to the main thread", async () => {
    cacheThread(SPAWN, [threadMessage(SPAWN, "s1")]);
    setup();
    await openThread("open spawn");

    await openThread("open main");
    await advance(1000);

    expect(overlay()).not.toBeInTheDocument();
    expect(shownIds()).toBe("m1");
  });

  it("shows nothing leaving a still-loading spawn for the main thread", async () => {
    listMessagesMock.mockReturnValueOnce(deferred<ReturnType<typeof page>>().promise);
    setup();
    await openThread("open spawn");
    await advance(CATCH_UP_SHOW_DELAY_MS - 50);

    await openThread("open main");
    await advance(1000);

    expect(overlay()).not.toBeInTheDocument();
  });

  it("covers a spawn → spawn switch to one not loaded yet", async () => {
    cacheThread(SPAWN, [threadMessage(SPAWN, "s1")]);
    listMessagesMock.mockReturnValueOnce(deferred<ReturnType<typeof page>>().promise);
    setup();
    await openThread("open spawn");
    await advance(1000);
    expect(overlay()).not.toBeInTheDocument();

    await openThread("open other spawn");
    await advance(CATCH_UP_SHOW_DELAY_MS);

    expect(overlay()).toBeInTheDocument();
    expect(listMessagesMock).toHaveBeenCalledWith(threadRead(OTHER_SPAWN));
  });

  it("covers a spawn opened on mobile too (same ChatContainer path)", async () => {
    const response = deferred<ReturnType<typeof page>>();
    listMessagesMock.mockReturnValueOnce(response.promise);
    setup({ surface: "mobile" });

    await openThread("open spawn");
    await advance(CATCH_UP_SHOW_DELAY_MS);
    expect(overlay()).toBeInTheDocument();
    expect(frame()).toHaveAttribute("aria-busy", "true");

    await act(async () => {
      response.resolve(page([threadMessage(SPAWN, "s1")]));
    });
    await advance(CATCH_UP_EXIT_MS);
    expect(overlay()).not.toBeInTheDocument();
    expect(shownIds()).toBe("s1");
  });

  it("never appears while a loaded spawn streams", async () => {
    cacheThread(SPAWN, [threadMessage(SPAWN, "s1")]);
    const { rerender } = setup({ busy: true });
    await openThread("open spawn");

    // The chat stream fans the spawn's live messages out to its cache.
    for (let i = 2; i < 12; i++) {
      act(() => {
        fanOutMessagesToThreadCaches(CHAT, [threadMessage(SPAWN, `s${i}`)]);
      });
      rerender({ busy: true });
      await advance(100);
    }

    expect(overlay()).not.toBeInTheDocument();
    expect(frame()).not.toHaveAttribute("aria-busy");
    expect(scrollTimelineToBottom).not.toHaveBeenCalled();
    expect(shownIds()?.split(",")).toHaveLength(11);
  });
});
