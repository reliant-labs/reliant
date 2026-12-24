import { act, fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi, beforeEach, afterEach } from "vitest";
import { ChatMessage } from "../ChatMessage";
import { ContentBlockType, MessageRole, StreamingState } from "../../../types/chat";
import type { Message } from "../../../types/chat";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { BranchNavigationProvider } from "../MessageChrome";
import { trackEvent } from "@/lib/analytics";
import { resetMessageFeedbackForTests } from "../messageFeedback";

vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));

vi.mock("../tool-renderers/RequestMachineToolRenderer", () => ({ RequestMachineCard: () => null, requestMachineReason: () => "" }));
vi.mock("../tool-renderers/DraftAutomationToolRenderer", () => ({ DraftAutomationCard: () => null, isDraftAutomationTool: () => false }));
vi.mock("../AskUserCard", () => ({ AskUserCard: () => null }));
vi.mock("../FailedSendStatus", () => ({ FailedSendStatus: () => null }));
vi.mock("../MessageAttachments", () => ({ MessageAttachments: () => null }));
vi.mock("../MessageGeneratedImages", () => ({ MessageGeneratedImages: () => null }));
vi.mock("../MessageGeneratedVideos", () => ({ MessageGeneratedVideos: () => null, isVideoMimeType: () => false }));
vi.mock("../../../hooks/tool-result-queries", () => ({ fetchFullToolBodies: vi.fn() }));
vi.mock("../../../hooks/chat-actions", () => ({}));
vi.mock("../ToolExecution", () => ({ ToolExecution: () => null }));
vi.mock("../ToolExecutionGroup", () => ({ ToolExecutionGroup: () => null }));
vi.mock("../ToolExecutionCollapsibleGroup", () => ({ ToolExecutionCollapsibleGroup: () => null }));

vi.mock("../MarkdownRenderer", () => ({
  MarkdownRenderer: ({ content }: { content: string }) => <div>{content}</div>,
}));

vi.mock("../../../store/chatStoreHooks", () => ({
  useActiveChatId: () => "chat-1",
  useChatIdOrActive: (chatId?: string | null) => chatId || "chat-1",
  useToolResultsByCallId: () => ({}),
  useToolCallStates: () => new Map(),
  useChat: () => ({ worktreeId: "worktree-1" }),
  useChatMessages: () => [],
  useStreamingMessages: () => [],
}));

vi.mock("../../../store/projectStore", () => ({
  useProjectStore: () => ({ id: "project-1" }),
}));

const branchChat = vi.fn();
const navigateToBranch = vi.fn();
vi.mock("../../../store/chatStore", () => ({
  useChatStore: { getState: () => ({ branchChat }) },
}));

vi.mock("../../../api/client", () => ({
  api: {},
}));

vi.mock("../../../lib/logger", () => ({
  logger: { debug: vi.fn(), error: vi.fn(), info: vi.fn(), warn: vi.fn() },
}));

vi.mock("../../../lib/toast-manager", () => ({ toast: { error: vi.fn() } }));

vi.mock("../../../lib/tabSwitchProfiler", () => ({
  tabSwitchProfiler: { isEnabled: () => false },
}));

vi.mock("../BranchOptionsMenu", () => ({ BranchOptionsMenu: () => null }));
vi.mock("../BranchToWorktreeModal", () => ({ BranchToWorktreeModal: () => null }));
vi.mock("../BranchToExistingWorktreeModal", () => ({
  BranchToExistingWorktreeModal: ({ onBranched }: { onBranched?: (id: string) => void }) => (
    <button onClick={() => onBranched?.("workspace-branch")}>Complete workspace branch</button>
  ),
}));
vi.mock("../CodeContextPill", () => ({ CodeContextPill: () => null }));

function buildMessage(role: MessageRole): Message {
  return {
    id: "msg-1",
    chatId: "chat-1",
    seq: BigInt(1),
    thread: "chat-1",
    role,
    streamingState: StreamingState.COMPLETE,
    contentBlocks: [
      { id: "b0", index: 0, type: ContentBlockType.TEXT, content: "Hello there." },
    ],
    createdAt: "2024-01-01T00:00:00.000Z",
    updatedAt: "2024-01-01T00:00:00.000Z",
    sequenceNumber: BigInt(1),
  } as Message;
}

function touch(x: number, y: number) {
  return { touches: [{ clientX: x, clientY: y }] };
}

function renderMobile(role: MessageRole) {
  return render(
    <SurfaceProvider surface="mobile">
      <BranchNavigationProvider onNavigate={navigateToBranch}>
        <ChatMessage message={buildMessage(role)} chatId="chat-1" />
      </BranchNavigationProvider>
    </SurfaceProvider>,
  );
}

function messageSurface(): HTMLElement {
  const el = document.querySelector(".user-message-content, .message-content");
  if (!(el instanceof HTMLElement)) throw new Error("message surface not found");
  return el;
}

describe("ChatMessage long-press actions (mobile)", () => {
  beforeEach(() => {
    vi.useFakeTimers();
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("opens the actions sheet from a discoverable button", () => {
    renderMobile(MessageRole.USER);
    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));

    expect(screen.getByRole("dialog")).toBeInTheDocument();
    expect(screen.getByText("Copy message")).toBeInTheDocument();
    expect(screen.getByText("Branch in place")).toBeInTheDocument();
    expect(screen.getByText("Branch to existing workspace")).toBeInTheDocument();
  });

  it("does not open the sheet on a short tap", () => {
    renderMobile(MessageRole.USER);
    const surface = messageSurface();

    fireEvent.touchStart(surface, touch(10, 10));
    vi.advanceTimersByTime(200);
    fireEvent.touchEnd(surface, touch(10, 10));
    vi.advanceTimersByTime(500);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("cancels when the touch moves past the threshold (scroll)", () => {
    renderMobile(MessageRole.ASSISTANT);
    const surface = messageSurface();

    fireEvent.touchStart(surface, touch(10, 10));
    vi.advanceTimersByTime(100);
    fireEvent.touchMove(surface, touch(10, 60));
    vi.advanceTimersByTime(500);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it("does not attach long-press handlers on desktop", () => {
    render(<ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" />);
    const surface = messageSurface();

    fireEvent.touchStart(surface, touch(10, 10));
    vi.advanceTimersByTime(500);

    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
  });

  it.each([MessageRole.USER, MessageRole.ASSISTANT])("branches and opens the new chat on mobile", async (role) => {
    branchChat.mockReset().mockResolvedValue({ id: "branch-1" });
    navigateToBranch.mockReset();
    renderMobile(role);
    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));
    await act(async () => {
      fireEvent.click(screen.getByText("Branch in place"));
    });
    expect(branchChat).toHaveBeenCalledWith("chat-1", "msg-1");
    expect(navigateToBranch).toHaveBeenCalledWith("branch-1");
  });

  it("routes to the branch created in an existing workspace", () => {
    navigateToBranch.mockReset();
    renderMobile(MessageRole.USER);
    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));
    fireEvent.click(screen.getByText("Branch to existing workspace"));
    fireEvent.click(screen.getByText("Complete workspace branch"));
    expect(navigateToBranch).toHaveBeenCalledWith("workspace-branch");
  });

  it.each([
    ["user", MessageRole.USER],
    ["assistant", MessageRole.ASSISTANT],
  ] as const)("opens the actions sheet when %s prose is pressed and held", (_n, role) => {
    const removeAllRanges = vi.fn();
    const spy = vi
      .spyOn(window, "getSelection")
      .mockReturnValue({ removeAllRanges } as unknown as Selection);
    try {
      renderMobile(role);
      const surface = messageSurface();
      // The press, not iOS's own selection and callout, owns the gesture.
      expect(surface.className).toContain("select-none");
      expect(surface.className).toContain("touch-callout");
      fireEvent.touchStart(surface, touch(10, 10));
      act(() => {
        vi.advanceTimersByTime(500);
      });
      expect(removeAllRanges).toHaveBeenCalled();
      expect(screen.getByRole("dialog")).toBeInTheDocument();
      expect(screen.getByText("Branch in place")).toBeInTheDocument();
    } finally {
      spy.mockRestore();
    }
  });

  it("suppresses Android's own long-press menu on prose", () => {
    renderMobile(MessageRole.USER);
    expect(fireEvent.contextMenu(messageSurface())).toBe(false);
  });

  it("opens the sheet by long-press on a turn's earlier message, which has no actions button", () => {
    render(
      <SurfaceProvider surface="mobile">
        <ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" turnEnd={false} />
      </SurfaceProvider>,
    );
    expect(screen.queryByRole("button", { name: "Message actions" })).not.toBeInTheDocument();
    fireEvent.touchStart(messageSurface(), touch(10, 10));
    act(() => {
      vi.advanceTimersByTime(500);
    });
    expect(screen.getByRole("dialog")).toBeInTheDocument();
  });

  it("rates an answer from the sheet, as ai_feedback", () => {
    const track = vi.mocked(trackEvent);
    track.mockReset();
    resetMessageFeedbackForTests();
    renderMobile(MessageRole.ASSISTANT);

    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));
    act(() => {
      vi.advanceTimersByTime(400);
    });
    expect(screen.getByRole("button", { name: "Good response" })).toHaveAttribute("aria-pressed", "false");
    fireEvent.click(screen.getByRole("button", { name: "Bad response" }));

    expect(track).toHaveBeenCalledWith("ai_feedback", {
      conversation_id: "chat-1",
      value: 0,
      score_id: "msg-1",
      message_id: "msg-1",
      thread_id: "chat-1",
    });

    // The sheet closes on a choice; reopened, it shows the chosen thumb.
    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));
    expect(screen.getByRole("button", { name: "Bad response" })).toHaveAttribute("aria-pressed", "true");
  });

  it("offers no rating in a prompt's sheet", () => {
    renderMobile(MessageRole.USER);
    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));
    expect(screen.queryByText("Good response")).not.toBeInTheDocument();
  });

  it("keeps the desktop surface selectable", () => {
    render(<ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" />);
    const surface = messageSurface();
    expect(surface.className).not.toContain("select-none");
    expect(surface.className).not.toContain("touch-callout");
    expect(fireEvent.contextMenu(surface)).toBe(true);
  });
});
