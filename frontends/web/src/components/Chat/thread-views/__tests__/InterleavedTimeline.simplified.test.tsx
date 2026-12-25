/**
 * The simplified thread through the real InterleavedTimeline, ChatMessage and
 * TurnWorkFold: the agent's prose stays on screen, each run of tool work
 * between it becomes one fold row, and the fold's contents come and go with
 * its header.
 *
 * Only the leaves are stubbed (virtualizer, markdown, tool cards, stores);
 * the timeline pass, the slicing and the fold are real.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { ContentBlockType, DisplayStyle, MessageRole, StreamingState } from "../../../../types/chat";
import type { Message } from "../../../../types/chat";
import { ApprovalSchema, ApprovalStatus } from "../../../../gen/reliant/v1/approval_pb";
import type { Approval } from "../../../../gen/reliant/v1/approval_pb";
import { InterleavedTimeline } from "../InterleavedTimeline";
import type { ErrorUpdate } from "../../../../types/streaming";
import { SurfaceProvider } from "../../../../lib/surfaceContext";
import { setChatThreadMode } from "../useChatThreadMode";

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

const settings = vi.hoisted(() => ({ store: new Map<string, string>() }));
vi.mock("../../../../services/settingsSync", async (importOriginal) => {
  const actual = await importOriginal<typeof import("../../../../services/settingsSync")>();
  return {
    ...actual,
    settingsSync: new Proxy(actual.settingsSync, {
      get(target, prop, receiver) {
        if (prop === "getSetting") return (key: string, fallback = "") => settings.store.get(key) || fallback;
        if (prop === "setSettingIfChanged") {
          return async (key: string, value: string) => {
            settings.store.set(key, value);
            return true;
          };
        }
        const value = Reflect.get(target, prop, receiver);
        return typeof value === "function" ? value.bind(target) : value;
      },
    }),
  };
});

vi.mock("../../../../store/threadActivityStore", () => ({
  useActiveThreads: () => [],
}));

vi.mock("../../../../hooks/useWorkflowExecutions", () => ({
  useWorkflowExecutions: () => ({
    data: null,
    allWorkflows: [],
    isLoading: false,
    error: null,
    refetch: async () => {},
  }),
}));

vi.mock("../../ToolExecution", () => ({
  workflowLifecycleToDisplayStatus: () => undefined,
  ToolExecution: ({
    toolCall,
    approval,
  }: {
    toolCall: { name: string };
    approval?: { status: number };
  }) => (
    <div data-testid="tool-card">
      <span>tool:{toolCall.name}</span>
      {approval?.status === 1 && <button type="button">Approve tool execution</button>}
    </div>
  ),
}));
vi.mock("../../ToolExecutionGroup", () => ({
  ToolExecutionGroup: () => <div data-testid="tool-group">group</div>,
}));
vi.mock("../../ToolExecutionCollapsibleGroup", () => ({
  ToolExecutionCollapsibleGroup: () => <div data-testid="tool-collapsible-group">collapsible</div>,
}));
vi.mock("../../MarkdownRenderer", () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div data-testid="text-run">{content}</div>,
}));
vi.mock("../../AskUserCard", () => ({
  AskUserCard: () => <div data-testid="ask-user-card">ask</div>,
}));
vi.mock("../../MessageGeneratedImages", () => ({
  MessageGeneratedImages: () => null,
}));
vi.mock("../../MessageGeneratedVideos", () => ({
  MessageGeneratedVideos: () => null,
  isVideoMimeType: (mime: string) => mime.startsWith("video/"),
}));
vi.mock("../../BranchOptionsMenu", () => ({ BranchOptionsMenu: () => null }));
vi.mock("../../BranchToWorktreeModal", () => ({ BranchToWorktreeModal: () => null }));
vi.mock("../../BranchToExistingWorktreeModal", () => ({ BranchToExistingWorktreeModal: () => null }));
vi.mock("../../CodeContextPill", () => ({ CodeContextPill: () => null }));
vi.mock("../../WorkflowErrorMessage", () => ({
  WorkflowErrorMessage: ({ error }: { error: { error_summary?: string } }) => <div data-testid="error-row">{error.error_summary}</div>,
}));

vi.mock("../../../../store/chatStoreHooks", () => ({
  useActiveChatId: () => "chat-1",
  useChatIdOrActive: (chatId?: string | null) => chatId || "chat-1",
  useToolResultsByCallId: () => ({}),
  useToolCallStates: () => new Map(),
  useChat: () => ({ worktreeId: "worktree-1" }),
  useChatMessages: () => [],
  useStreamingMessages: () => [],
}));
vi.mock("../../../../store/projectStore", () => ({ useProjectStore: () => ({ id: "project-1" }) }));
vi.mock("../../../../store/chatStore", () => ({
  useChatStore: { getState: () => ({ branchChat: vi.fn() }) },
}));
vi.mock("../../../../api/client", () => ({ api: {} }));
vi.mock("../../../../lib/logger", () => ({
  logger: { debug: vi.fn(), error: vi.fn(), info: vi.fn(), warn: vi.fn() },
}));
vi.mock("../../../../lib/toast-manager", () => ({ toast: { error: vi.fn() } }));
vi.mock("../../../../lib/tabSwitchProfiler", () => ({ tabSwitchProfiler: { isEnabled: () => false } }));

const { scrollToIndex } = vi.hoisted(() => ({ scrollToIndex: vi.fn() }));

// jsdom has no layout: render every row instead of the visible window.
vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: (options: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: options.count }, (_, index) => ({
        index,
        key: index,
        start: 0,
        end: 0,
        size: 0,
        lane: 0,
      })),
    getTotalSize: () => 0,
    measureElement: () => {},
    containerRef: () => {},
    scrollToIndex,
    scrollToEnd: () => {},
  }),
}));

type Block = Record<string, unknown>;
const text = (i: number, content: string): Block => ({
  id: `b${i}`,
  index: i,
  type: ContentBlockType.TEXT,
  content,
});
const tool = (i: number, name: string, callId: string): Block => ({
  id: `b${i}`,
  index: i,
  type: ContentBlockType.TOOL_CALL,
  toolName: name,
  toolCallId: callId,
  input: "{}",
});

function message(
  seq: number,
  role: MessageRole,
  contentBlocks: Block[],
  streamingState = StreamingState.COMPLETE,
): Message {
  const at = new Date(Date.UTC(2026, 0, 1, 0, 0, seq * 10)).toISOString();
  return {
    id: `m${seq}`,
    chatId: "chat-1",
    seq: BigInt(seq),
    thread: "chat-1",
    role,
    streamingState,
    contentBlocks: contentBlocks.map((block, i) => ({ ...block, id: `m${seq}-${block.id as string}`, index: i })),
    createdAt: at,
    updatedAt: at,
    sequenceNumber: BigInt(seq),
  } as unknown as Message;
}

const user = (seq: number, content: string) => message(seq, MessageRole.USER, [text(0, content)]);
const assistant = (seq: number, blocks: Block[], state = StreamingState.COMPLETE) =>
  message(seq, MessageRole.ASSISTANT, blocks, state);

// user, then one agent turn: narration+tool, tool, final answer.
const finishedTurn = (): Message[] => [
  user(1, "Fix the flaky test"),
  assistant(2, [text(0, "Let me look at the test."), tool(1, "read_file", "call-read")]),
  assistant(3, [tool(0, "bash", "call-bash")]),
  assistant(4, [text(0, "Fixed: the race is gone.")]),
];

const pendingApproval = (blockId: string): Approval =>
  create(ApprovalSchema, {
    id: "approval-1",
    chatId: "chat-1",
    entityId: blockId,
    title: "Run it?",
    status: ApprovalStatus.PENDING,
    createdAt: new Date().toISOString(),
  });

function renderTimeline(
  messages: Message[],
  props: { isStreaming?: boolean; approvals?: Approval[]; errorEvents?: ErrorUpdate[]; surface?: "desktop" | "mobile" } = {},
) {
  const element = (next: Message[], p: typeof props) => (
    <SurfaceProvider surface={p.surface ?? "mobile"}>
      <InterleavedTimeline
        messages={next}
        chatId="chat-1"
        isStreaming={p.isStreaming ?? false}
        approvals={p.approvals}
        errorEvents={p.errorEvents}
      />
    </SurfaceProvider>
  );
  const result = render(element(messages, props));
  return { ...result, rerenderWith: (next: Message[], p: typeof props = props) => result.rerender(element(next, p)) };
}

const fold = () => screen.getByTestId("turn-work-fold");
/** The timeline's rows, in order, each named by what it shows. */
const rowSequence = () =>
  Array.from(document.querySelectorAll("[data-timeline-index]"))
    .sort((a, b) => Number(a.getAttribute("data-timeline-index")) - Number(b.getAttribute("data-timeline-index")))
    .map((row) => {
      if (row.querySelector('[data-testid="turn-work-fold"]')) return "fold";
      if (row.querySelector('[data-testid="ask-user-card"]')) return "ask-card";
      if (row.querySelector('[data-testid="error-row"]')) return "error";
      const card = row.querySelector('[data-testid="tool-card"]');
      if (card) return card.textContent?.replace(/Approve tool execution/, "") ?? "tool";
      // The message itself, not the phone's date separator above it, the
      // hover toolbar floating over it or the phone's time-and-actions line.
      const message = row.querySelector('[data-testid^="message-"]')?.cloneNode(true) as HTMLElement | undefined;
      message
        ?.querySelectorAll(`${FLOATING_ACTIONS}, [data-testid="message-actions-mobile"]`)
        .forEach((toolbar) => toolbar.remove());
      return message?.textContent?.trim() || "empty";
    });
/** The hover toolbar a message floats when the actions row is not under it. */
const FLOATING_ACTIONS = '[data-testid="message-actions-floating"]';
/** The actions rows in the flow, under the rows that end their turns. */
const inFlowActionRows = () =>
  Array.from(document.querySelectorAll(".message-actions")).filter((row) => !row.matches(FLOATING_ACTIONS));
const foldButton = () => within(fold()).getAllByRole("button")[0];
const visible = (content: string) => screen.queryByText(content) !== null;

beforeEach(() => {
  settings.store.clear();
  scrollToIndex.mockClear();
  window.matchMedia = vi.fn().mockImplementation((query: string) => ({
    matches: false,
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  })) as unknown as typeof window.matchMedia;
});

afterEach(() => cleanup());

describe("InterleavedTimeline simplified thread", () => {
  it("detailed mode renders every message and no fold", () => {
    settings.store.set("appearance.chatThreadMode", "detailed");
    renderTimeline(finishedTurn());

    expect(screen.queryByTestId("turn-work-fold")).toBeNull();
    expect(visible("Let me look at the test.")).toBe(true);
    expect(visible("Fixed: the race is gone.")).toBe(true);
    expect(screen.getAllByTestId("tool-card")).toHaveLength(2);
  });

  it("keeps the agent's prose on screen and folds only the tool run between it", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline(finishedTurn());

    expect(visible("Fix the flaky test")).toBe(true);
    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    expect(foldButton()).toHaveAttribute("aria-expanded", "false");
    expect(foldButton()).toHaveTextContent(/^Activity · 2 other tools/);
    expect(visible("Let me look at the test.")).toBe(true);
    expect(visible("Fixed: the race is gone.")).toBe(true);
    expect(screen.queryAllByTestId("tool-card")).toHaveLength(0);

    // question, narration, fold, answer — in transcript order.
    const follows = (a: Node, b: Node) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    expect(follows(screen.getByText("Fix the flaky test"), screen.getByText("Let me look at the test."))).toBe(true);
    expect(follows(screen.getByText("Let me look at the test."), fold())).toBe(true);
    expect(follows(fold(), screen.getByText("Fixed: the race is gone."))).toBe(true);
  });

  // The preview's long fixture chat shows "Activity · 1 file read · 1 command"
  // and no "Explored …" row: that IS the fold, collapsed, as on main. On the
  // desktop a run groups its reads only when it has two or more (ChatMessage,
  // readOnly.length > 1); the phone never groups reads, as on main.
  it("collapses a realistic research run into one fold whose open body groups its reads (desktop)", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    const reads = ["view", "view", "view", "view", "view", "grep", "grep", "grep"];
    renderTimeline([
      user(1, "Move tax rates behind the pricing config"),
      assistant(2, [
        text(0, "I will start by finding every place that reads a tax rate."),
        ...reads.map((name, i) => tool(i + 1, name, `call-r${i}`)),
        tool(reads.length + 1, "shell", "call-s0"),
      ]),
      assistant(3, [text(0, "Three call sites.")]),
    ], { surface: "desktop" });

    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    expect(foldButton()).toHaveAttribute("aria-expanded", "false");
    expect(foldButton()).toHaveTextContent(/^Activity · 5 files read · 3 searches · 1 command/);
    expect(screen.queryByTestId("tool-collapsible-group")).toBeNull();

    fireEvent.click(foldButton());
    expect(screen.getAllByTestId("tool-collapsible-group")).toHaveLength(1);
  });

  it("opens a run with a single read onto its rows: one read is never an Explored group (desktop)", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Fix the flaky test"),
      assistant(2, [text(0, "Let me look."), tool(1, "view", "call-v"), tool(2, "shell", "call-s")]),
      assistant(3, [text(0, "Fixed.")]),
    ], { surface: "desktop" });

    expect(foldButton()).toHaveTextContent(/^Activity · 1 file read · 1 command/);
    fireEvent.click(foldButton());
    expect(screen.queryByTestId("tool-collapsible-group")).toBeNull();
  });

  it("reveals the tool calls when the fold is expanded, never a second copy of the prose", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline(finishedTurn());

    fireEvent.click(foldButton());

    expect(foldButton()).toHaveAttribute("aria-expanded", "true");
    expect(screen.getAllByTestId("tool-card")).toHaveLength(2);
    expect(screen.getAllByText("Let me look at the test.")).toHaveLength(1);
    expect(screen.getAllByText("Fixed: the race is gone.")).toHaveLength(1);

    fireEvent.click(foldButton());
    expect(screen.queryAllByTestId("tool-card")).toHaveLength(0);
  });

  it("cuts a message around its tool run and gives it one set of actions", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Check it"),
      assistant(2, [text(0, "Reading first."), tool(1, "read_file", "call-read"), text(2, "Looks right.")]),
    ]);

    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    const follows = (a: Node, b: Node) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    expect(follows(screen.getByText("Reading first."), fold())).toBe(true);
    expect(follows(fold(), screen.getByText("Looks right."))).toBe(true);
    // The chrome is the message's last prose slice's alone (the phone's
    // actions button; the user message has its own).
    expect(screen.getByTestId("message-m2-prose")).toHaveTextContent("Reading first.");
    expect(screen.getByTestId("message-m2")).toHaveTextContent("Looks right.");
    expect(within(screen.getByTestId("message-m2")).getAllByRole("button", { name: "Message actions" })).toHaveLength(1);
    expect(within(screen.getByTestId("message-m2-prose")).queryByRole("button", { name: "Message actions" })).toBeNull();
  });

  it("keeps a question at its place: tool, ask_user, tool is fold / card / fold", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Set it up"),
      assistant(2, [tool(0, "read_file", "call-read")]),
      assistant(3, [tool(0, "ask_user", "call-ask")]),
      assistant(4, [tool(0, "bash", "call-bash")]),
      assistant(5, [text(0, "Set up.")]),
    ]);

    expect(rowSequence()).toEqual(["Set it up", "fold", "ask-card", "fold", "Set up."]);
    // Opening a fold never brings the card in with it, or moves it.
    for (const header of screen.getAllByTestId("turn-work-fold")) {
      fireEvent.click(within(header).getAllByRole("button")[0]);
    }
    expect(screen.getAllByTestId("ask-user-card")).toHaveLength(1);
    expect(rowSequence()).toEqual(["Set it up", "fold", "ask-card", "fold", "Set up."]);
  });

  it("keeps a generated image at its place in the middle of a run, even inside one tools segment", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Make a logo"),
      assistant(2, [tool(0, "read_file", "call-read"), tool(1, "generate_image", "call-img"), tool(2, "bash", "call-bash")]),
      assistant(3, [text(0, "Logo ready.")]),
    ]);

    expect(rowSequence()).toEqual(["Make a logo", "fold", "tool:generate_image", "fold", "Logo ready."]);
  });

  it("keeps a call awaiting approval at its place in the run", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Deploy it"),
      assistant(2, [tool(0, "read_file", "call-read"), tool(1, "bash", "call-bash"), tool(2, "read_file", "call-read-2")]),
    ], { approvals: [pendingApproval("m2-b1")] });

    expect(rowSequence()).toEqual(["Deploy it", "fold", "tool:bash", "fold"]);
    expect(screen.getAllByRole("button", { name: /approve tool execution/i })).toHaveLength(1);
  });

  it("puts an error that happened mid-run between the folds either side of it", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Go"),
      assistant(2, [tool(0, "read_file", "call-read")]),
      assistant(4, [tool(0, "bash", "call-bash")]),
      assistant(5, [text(0, "Recovered.")]),
    ], {
      errorEvents: [{
        id: "error-1",
        update_type: "error",
        chat_id: "chat-1",
        activity_type: "CallLLM",
        activity_id: "1",
        error_message: "provider error",
        error_summary: "Provider hiccup",
        // Between m2 (00:00:20) and m4 (00:00:40).
        timestamp: new Date(Date.UTC(2026, 0, 1, 0, 0, 30)).toISOString(),
        sequence_number: 1,
      } as ErrorUpdate],
    });

    expect(rowSequence()).toEqual(["Go", "fold", "error", "fold", "Recovered."]);
  });

  it.each(["simplified", "detailed"])("orders two events after the same message by time (%s)", (mode) => {
    settings.store.set("appearance.chatThreadMode", mode);
    const error = (id: string, summary: string, seconds: number) => ({
      id: `error-${id}`,
      update_type: "error",
      chat_id: "chat-1",
      activity_type: "CallLLM",
      activity_id: id,
      error_message: summary,
      error_summary: summary,
      timestamp: new Date(Date.UTC(2026, 0, 1, 0, 0, seconds)).toISOString(),
      sequence_number: Number(id),
    }) as ErrorUpdate;
    renderTimeline([
      user(1, "Go"),
      assistant(2, [tool(0, "read_file", "call-read")]),
      assistant(4, [text(0, "Recovered.")]),
    ], { errorEvents: [error("1", "First failure", 25), error("2", "Second failure", 28)] });

    expect(screen.getAllByTestId("error-row").map((row) => row.textContent)).toEqual(["First failure", "Second failure"]);
  });

  it("folds an orchestrator's sub-agent mail and tool runs into one row", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    const mail = (seq: number, subject: string): Message => ({
      ...user(seq, `Full report ${seq}`),
      sender: { threadId: `child-${seq}`, kind: 1, subject, title: `agent ${seq}` },
    }) as unknown as Message;
    renderTimeline([
      user(1, "Fan out"),
      assistant(2, [tool(0, "spawn", "call-spawn")]),
      mail(3, "Research done"),
      assistant(4, [tool(0, "bash", "call-bash")]),
      mail(5, "Review done"),
      mail(6, "Tests done"),
      assistant(7, [text(0, "Everyone reported back.")]),
    ]);

    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    expect(foldButton()).toHaveTextContent("3 agent messages");
    expect(screen.queryByText("Research done")).toBeNull();
    expect(visible("Everyone reported back.")).toBe(true);

    fireEvent.click(foldButton());
    expect(screen.getAllByTestId("agent-message-subject").map((el) => el.textContent)).toEqual([
      "Research done", "Review done", "Tests done",
    ]);
  });

  it("keeps a pending-approval call and an ask_user card visible while collapsed", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    const messages = [
      user(1, "Deploy it"),
      assistant(2, [text(0, "Checking first."), tool(1, "read_file", "call-read")]),
      assistant(3, [tool(0, "bash", "call-bash")]),
      assistant(4, [tool(0, "ask_user", "call-ask"), text(1, "Need your call.")]),
    ];
    renderTimeline(messages, { approvals: [pendingApproval("m3-b0")] });

    expect(foldButton()).toHaveAttribute("aria-expanded", "false");
    expect(visible("Checking first.")).toBe(true);
    expect(screen.getByRole("button", { name: /approve tool execution/i })).toBeInTheDocument();
    expect(screen.getByTestId("ask-user-card")).toBeInTheDocument();
    // Nothing else of the work leaks out: only the approval's own card.
    expect(screen.getAllByTestId("tool-card")).toHaveLength(1);
  });

  it("shows the pending approval exactly once when the fold is expanded", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    const messages = [
      user(1, "Deploy it"),
      assistant(2, [text(0, "Checking first."), tool(1, "read_file", "call-read")]),
      assistant(3, [tool(0, "bash", "call-bash")]),
      assistant(4, [text(0, "Waiting on you.")]),
    ];
    renderTimeline(messages, { approvals: [pendingApproval("m3-b0")] });

    expect(screen.getAllByRole("button", { name: /approve tool execution/i })).toHaveLength(1);
    fireEvent.click(foldButton());

    expect(visible("Checking first.")).toBe(true);
    expect(screen.getAllByRole("button", { name: /approve tool execution/i })).toHaveLength(1);
  });

  it("labels the fold of a streaming turn with its current action", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    const messages = [
      user(1, "Run the suite"),
      assistant(2, [text(0, "Starting."), tool(1, "bash", "call-bash")]),
      assistant(3, [tool(0, "bash", "call-bash-2")], StreamingState.STREAMING),
    ];
    renderTimeline(messages, { isStreaming: true });

    expect(fold()).toHaveAttribute("data-live", "true");
    expect(foldButton()).toHaveTextContent(/^bash/);
    expect(foldButton()).toHaveAttribute("aria-expanded", "false");
    expect(visible("Starting.")).toBe(true);
  });

  it("is no longer live once the agent writes after its tool run", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([
      user(1, "Run the suite"),
      assistant(2, [tool(0, "bash", "call-bash")]),
      assistant(3, [text(0, "All green.")], StreamingState.STREAMING),
    ], { isStreaming: true });

    expect(fold()).toHaveAttribute("data-live", "false");
    expect(foldButton()).toHaveTextContent(/^Activity/);
  });

  it("keeps successful spawn notices inspectable inside one activity and unchanged in detailed mode", async () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    const completion = {
      ...assistant(3, [text(0, 'spawn "research" completed')]),
      role: MessageRole.SYSTEM,
      displayStyle: DisplayStyle.INFO,
    };
    renderTimeline([
      user(1, "Investigate"),
      assistant(2, [tool(0, "read_file", "read")]),
      completion,
      assistant(4, [tool(0, "bash", "check")]),
      assistant(5, [text(0, "Verified.")]),
    ]);
    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    expect(visible('spawn "research" completed')).toBe(false);
    fireEvent.click(foldButton());
    expect(visible('spawn "research" completed')).toBe(true);
    expect(visible("Verified.")).toBe(true);
    await act(async () => setChatThreadMode("detailed"));
    expect(screen.queryByTestId("turn-work-fold")).toBeNull();
    expect(visible('spawn "research" completed')).toBe(true);
  });

  it("switches modes through the setting without remount errors", async () => {
    settings.store.set("appearance.chatThreadMode", "detailed");
    const errors = vi.spyOn(console, "error").mockImplementation(() => {});
    renderTimeline(finishedTurn());
    expect(screen.queryByTestId("turn-work-fold")).toBeNull();

    await act(async () => setChatThreadMode("simplified"));
    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    expect(screen.queryAllByTestId("tool-card")).toHaveLength(0);

    await act(async () => setChatThreadMode("detailed"));
    expect(screen.queryByTestId("turn-work-fold")).toBeNull();
    expect(screen.getAllByTestId("tool-card")).toHaveLength(2);

    await act(async () => setChatThreadMode("simplified"));
    expect(screen.getAllByTestId("turn-work-fold")).toHaveLength(1);
    expect(errors).not.toHaveBeenCalled();
    errors.mockRestore();
  });

  it("scroll-to-message for a message that lives only in the fold lands on the fold", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline(finishedTurn());

    // m3 is a tool-only message: it has no row of its own, only a place in the fold.
    expect(() =>
      act(() => {
        window.dispatchEvent(new CustomEvent("scroll-to-message", { detail: { messageId: "m3" } }));
      }),
    ).not.toThrow();

    expect(scrollToIndex).toHaveBeenCalledTimes(1);
    const foldRow = fold().closest("[data-timeline-index]");
    expect(scrollToIndex).toHaveBeenCalledWith(Number(foldRow?.getAttribute("data-timeline-index")), expect.anything());
  });

  it("scroll-to-message for a message with prose lands on its prose row", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline(finishedTurn());

    // m2 is cut in two: its narration row and its part of the fold.
    act(() => {
      window.dispatchEvent(new CustomEvent("scroll-to-message", { detail: { messageId: "m2" } }));
    });

    const proseRow = screen.getByText("Let me look at the test.").closest("[data-timeline-index]");
    expect(scrollToIndex).toHaveBeenCalledWith(Number(proseRow?.getAttribute("data-timeline-index")), expect.anything());
  });
});

// The last message of a finished thread keeps copy, branch and the time, on
// screen, whatever row the turn's work leaves after it.
describe("InterleavedTimeline: the last answer's actions", () => {
  const spawnCompleted = (seq: number) => ({
    ...assistant(seq, [text(0, 'spawn "research" completed')]),
    role: MessageRole.SYSTEM,
    displayStyle: DisplayStyle.INFO,
  });

  /** The actions row under message `id`, asserted to hold copy, branch and the time. */
  const actionsUnder = (id: string) => {
    const row = within(screen.getByTestId(`message-${id}`))
      .getAllByRole("button", { name: "Copy message" })
      .map((button) => button.closest(".message-actions"))
      .find((actions) => actions && !actions.matches(FLOATING_ACTIONS));
    if (!(row instanceof HTMLElement)) throw new Error(`no actions row under ${id}`);
    expect(within(row).getByRole("button", { name: "Branch from message" })).toBeInTheDocument();
    expect(row.querySelector("time")).not.toBeNull();
    return row;
  };

  for (const mode of ["simplified", "detailed"] as const) {
    describe(`${mode} thread`, () => {
      beforeEach(() => settings.store.set("appearance.chatThreadMode", mode));

      it("shows them under the final answer", () => {
        renderTimeline(finishedTurn(), { surface: "desktop" });
        expect(actionsUnder("m4")).not.toHaveClass("opacity-0");
        // One actions row per exchange: the answer took the prompt's.
        expect(inFlowActionRows()).toHaveLength(1);
        // Every other message floats copy and the time on hover: the prompt
        // and the turn's earlier narration are never out of reach.
        for (const id of ["m1", "m2"]) {
          const floating = document.querySelector(`[data-testid^="message-${id}"] ${FLOATING_ACTIONS}`);
          expect(floating).toHaveClass("opacity-0", "group-hover:opacity-100");
          expect(within(floating as HTMLElement).getByRole("button", { name: "Copy message" })).toBeInTheDocument();
          expect(floating?.querySelector("time")).not.toBeNull();
        }
      });

      it("keeps them under the final answer when a routine notice follows it", () => {
        renderTimeline([...finishedTurn(), spawnCompleted(5)], { surface: "desktop" });
        expect(actionsUnder("m4")).not.toHaveClass("opacity-0");
      });

      it("hands the on-screen actions to the next turn's answer", () => {
        renderTimeline([...finishedTurn(), user(5, "And the other one?"), assistant(6, [text(0, "Also fixed.")])], {
          surface: "desktop",
        });
        expect(actionsUnder("m4")).toHaveClass("opacity-0", "group-hover:opacity-100");
        expect(actionsUnder("m6")).not.toHaveClass("opacity-0");
      });

      it("never shows them under the answer of a turn still running", () => {
        renderTimeline(
          [...finishedTurn().slice(0, 3), assistant(4, [text(0, "Fixed: the race")], StreamingState.STREAMING)],
          { surface: "desktop", isStreaming: true },
        );
        expect(within(screen.getByTestId("message-m4")).queryByRole("button", { name: "Copy message" })).toBeNull();
      });

      it("floats them over the last message once it is written, while its run goes on", () => {
        const written = [...finishedTurn().slice(0, 3), assistant(4, [text(0, "Fixed: the race is gone.")])];
        const { rerenderWith } = renderTimeline(
          [...written.slice(0, 3), assistant(4, [text(0, "Fixed: the race")], StreamingState.STREAMING)],
          { surface: "desktop", isStreaming: true },
        );
        rerenderWith(written);
        const floating = within(screen.getByTestId("message-m4")).getByTestId("message-actions-floating");
        expect(within(floating).getByRole("button", { name: "Copy message" })).toBeInTheDocument();
        // The run may still add to the turn: no row in the flow yet.
        expect(inFlowActionRows()).toHaveLength(0);
      });
    });
  }

  it("keeps them under an answer whose message ends in a tool run (simplified)", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([user(1, "Ship it"), assistant(2, [text(0, "Shipped."), tool(1, "bash", "call-push")])], {
      surface: "desktop",
    });
    expect(rowSequence()).toEqual(["Ship it", expect.stringMatching(/^Shipped\./), "fold"]);
    expect(actionsUnder("m2")).not.toHaveClass("opacity-0");
  });

  it("puts no actions row under narration while its run is still live (simplified)", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline(
      [
        user(1, "Run the suite"),
        assistant(2, [text(0, "Starting."), tool(1, "bash", "call-bash")]),
        assistant(3, [tool(0, "bash", "call-bash-2")], StreamingState.STREAMING),
      ],
      { surface: "desktop", isStreaming: true },
    );
    expect(fold()).toHaveAttribute("data-live", "true");
    expect(inFlowActionRows()).toHaveLength(0);
    // The narration itself is finished: it floats its actions on hover.
    expect(within(screen.getByTestId("message-m2")).getByTestId("message-actions-floating")).toBeInTheDocument();
  });

  it("gives the final answer its actions button on the phone", () => {
    settings.store.set("appearance.chatThreadMode", "simplified");
    renderTimeline([...finishedTurn(), spawnCompleted(5)], { surface: "mobile" });
    expect(within(screen.getByTestId("message-m4")).getByRole("button", { name: "Message actions" })).toBeInTheDocument();
  });
});
