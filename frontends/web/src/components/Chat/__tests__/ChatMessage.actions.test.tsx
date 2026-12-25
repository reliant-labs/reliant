import { fireEvent, render, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ChatMessage } from "../ChatMessage";
import { ContentBlockType, MessageRole, StreamingState } from "../../../types/chat";
import type { Message } from "../../../types/chat";
import { SurfaceProvider } from "../../../lib/surfaceContext";
import { failedSendId } from "../../../lib/pendingSends";
import { trackEvent } from "@/lib/analytics";
import { resetMessageFeedbackForTests } from "../messageFeedback";

vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));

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

vi.mock("../../../store/chatStore", () => ({
  useChatStore: { getState: () => ({ branchChat: vi.fn() }) },
  canRetryFailedSend: () => false,
  failedSendRecipients: () => [],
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
  BranchToExistingWorktreeModal: () => null,
}));
vi.mock("../CodeContextPill", () => ({ CodeContextPill: () => null }));

function buildMessage(role: MessageRole, id = "msg-1"): Message {
  return {
    id,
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

function actionsRow(): HTMLElement {
  const el = screen
    .getByRole("button", { name: "Copy message" })
    .closest(".message-actions");
  if (!(el instanceof HTMLElement)) throw new Error("actions row not found");
  return el;
}

// §2.3 / §2.5 of the chat design: the actions sit in the flow, under the
// bubble or the answer. Nothing floats over the message, and no band is
// reserved above it.
describe("ChatMessage actions row", () => {
  it("puts copy, branch and the time under an answer, in the flow", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage />);

    const row = actionsRow();
    expect(row).toHaveClass("flex", "h-7", "text-meta");
    expect(row).not.toHaveClass("absolute", "sticky");
    expect(row.parentElement).not.toHaveClass("absolute");
    expect(screen.getByRole("button", { name: "Branch from message" }).closest(".message-actions")).toBe(row);
    // Buttons first, then the time.
    expect(row.lastElementChild?.tagName).toBe("TIME");
    expect(row.textContent).toMatch(/ago/);
  });

  it("puts copy and the time under a user bubble, without branch", () => {
    render(<ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" isLatestMessage />);

    const row = actionsRow();
    expect(row.querySelector("time")).not.toBeNull();
    expect(screen.queryByRole("button", { name: "Branch from message" })).not.toBeInTheDocument();
  });

  it.each([
    ["assistant", MessageRole.ASSISTANT],
    ["user", MessageRole.USER],
  ])("keeps the latest %s turn's actions on screen", (_label, role) => {
    render(<ChatMessage message={buildMessage(role)} chatId="chat-1" isLatestMessage />);
    expect(actionsRow()).not.toHaveClass("opacity-0");
  });

  it.each([
    ["assistant", MessageRole.ASSISTANT],
    ["user", MessageRole.USER],
  ])("reveals an older %s turn's actions on hover or focus", (_label, role) => {
    render(<ChatMessage message={buildMessage(role)} chatId="chat-1" />);
    expect(actionsRow()).toHaveClass("opacity-0", "group-hover:opacity-100", "group-focus-within:opacity-100");
  });

  it("never shows the actions under a streaming answer", () => {
    render(
      <ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage isStreaming />,
    );
    expect(screen.queryByRole("button", { name: "Copy message" })).not.toBeInTheDocument();
  });

  it("leaves the actions row to the row that ends the turn, and floats them on hover", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" turnEnd={false} />);
    const floating = screen.getByTestId("message-actions-floating");
    expect(document.querySelectorAll(".message-actions")).toHaveLength(1);
    expect(floating).toHaveClass("absolute", "opacity-0", "group-hover:opacity-100");
    expect(within(floating).getByRole("button", { name: "Copy message" })).toBeInTheDocument();
    expect(within(floating).getByRole("button", { name: "Branch from message" })).toBeInTheDocument();
    expect(floating.querySelector("time")).not.toBeNull();
  });

  it("leaves a prompt's actions row to the answer that follows it, and floats copy and the time", () => {
    render(<ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" turnEnd={false} />);
    const floating = screen.getByTestId("message-actions-floating");
    expect(document.querySelectorAll(".message-actions")).toHaveLength(1);
    expect(within(floating).getByRole("button", { name: "Copy message" })).toBeInTheDocument();
    expect(floating.querySelector("time")).not.toBeNull();
  });

  it("floats nothing over the row still being written", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" turnEnd={false} isStreaming isLatestMessage />);
    expect(screen.queryByRole("button", { name: "Copy message" })).not.toBeInTheDocument();
  });

  it("floats nothing over a row that has its actions row", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" turnEnd />);
    expect(screen.queryByTestId("message-actions-floating")).toBeNull();
  });

  it("keeps the actions under the latest prompt while nothing has answered it", () => {
    render(<ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" isLatestMessage turnEnd />);
    expect(actionsRow()).not.toHaveClass("opacity-0");
  });

  it("puts the not-sent line under a failed send in the actions row's place", () => {
    render(
      <ChatMessage message={buildMessage(MessageRole.USER, failedSendId("c1"))} chatId="chat-1" isLatestMessage turnEnd />,
    );
    expect(screen.getByTestId("failed-send-status")).toHaveTextContent("Not sent");
    expect(screen.queryByRole("button", { name: "Copy message" })).not.toBeInTheDocument();
  });

  it("reserves no band above the message", () => {
    const { container } = render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" />);
    expect(container.querySelector(".pt-7")).toBeNull();
  });

  it("shows no actions row on mobile, where the actions sheet holds them", () => {
    render(
      <SurfaceProvider surface="mobile">
        <ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage />
      </SurfaceProvider>,
    );

    expect(screen.queryByRole("button", { name: "Branch from message" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Message actions" })).toBeInTheDocument();
  });

  it("omits the actions entirely from the pinned header breadcrumb", () => {
    render(
      <ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" pinned />,
    );

    expect(screen.queryByRole("button", { name: "Copy message" })).not.toBeInTheDocument();
  });
});

// Slice 5 of LLM observability: a rating is the `ai_feedback` product event
// (forge pkg/observe/genai/scores.go), which control-plane turns into a
// `user_feedback` score on the conversation.
describe("ChatMessage feedback (thumbs up/down)", () => {
  const track = vi.mocked(trackEvent);

  beforeEach(() => {
    track.mockReset();
    resetMessageFeedbackForTests();
  });

  const up = () => screen.getByRole("button", { name: "Good response" });
  const down = () => screen.getByRole("button", { name: "Bad response" });

  it("puts the thumbs in the answer's actions row, after branch and before the time", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage />);

    const row = actionsRow();
    expect(up().closest(".message-actions")).toBe(row);
    expect(down().closest(".message-actions")).toBe(row);
    const order = Array.from(row.querySelectorAll("button, time")).map(
      (el) => el.getAttribute("aria-label") ?? el.tagName,
    );
    expect(order).toEqual(["Copy message", "Branch from message", "Good response", "Bad response", "TIME"]);
    expect(up()).toHaveAttribute("aria-pressed", "false");
    expect(down()).toHaveAttribute("aria-pressed", "false");
  });

  it("sends ai_feedback for the reply's own chat, with the message as the score id", () => {
    const message = { ...buildMessage(MessageRole.ASSISTANT, "msg-7"), chatId: "chat-parent", thread: "thread-a" };
    render(<ChatMessage message={message} chatId="chat-branch" isLatestMessage />);

    fireEvent.click(up());

    expect(track).toHaveBeenCalledTimes(1);
    expect(track).toHaveBeenCalledWith("ai_feedback", {
      conversation_id: "chat-parent",
      value: 1,
      score_id: "msg-7",
      message_id: "msg-7",
      thread_id: "thread-a",
    });
    expect(up()).toHaveAttribute("aria-pressed", "true");
    expect(up()).toHaveClass("text-foreground");
  });

  it("re-sends under the same score id when the other thumb is chosen, and not for the same one", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage />);

    fireEvent.click(up());
    fireEvent.click(up());
    fireEvent.click(down());

    expect(track.mock.calls.map(([name, props]) => [name, props?.value, props?.score_id])).toEqual([
      ["ai_feedback", 1, "msg-1"],
      ["ai_feedback", 0, "msg-1"],
    ]);
    expect(up()).toHaveAttribute("aria-pressed", "false");
    expect(down()).toHaveAttribute("aria-pressed", "true");
  });

  it("keeps the choice when the row is rendered again", () => {
    const { unmount } = render(
      <ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage />,
    );
    fireEvent.click(down());
    unmount();

    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage />);
    expect(down()).toHaveAttribute("aria-pressed", "true");
  });

  it("offers no thumbs under a prompt", () => {
    render(<ChatMessage message={buildMessage(MessageRole.USER)} chatId="chat-1" isLatestMessage />);
    expect(screen.queryByRole("button", { name: "Good response" })).not.toBeInTheDocument();
  });

  it("offers no thumbs under a streaming answer", () => {
    render(
      <ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" isLatestMessage isStreaming />,
    );
    expect(screen.queryByRole("button", { name: "Good response" })).not.toBeInTheDocument();
  });

  it("offers no thumbs on a row that a later row of the turn follows", () => {
    render(<ChatMessage message={buildMessage(MessageRole.ASSISTANT)} chatId="chat-1" turnEnd={false} />);
    expect(screen.queryByRole("button", { name: "Good response" })).not.toBeInTheDocument();
  });

  it("offers no thumbs on a message that is not stored yet", () => {
    render(
      <ChatMessage message={buildMessage(MessageRole.ASSISTANT, "optimistic-1")} chatId="chat-1" isLatestMessage />,
    );
    expect(screen.queryByRole("button", { name: "Good response" })).not.toBeInTheDocument();
  });
});
