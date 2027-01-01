/**
 * Replying from a message's own actions, and how a message with a quote in it
 * is shown: "Reply to part" for the keyboard, screen readers and the phone,
 * and the "> " lines of a sent message as a quote.
 */

import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useRef, useState } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ChatMessage } from "../ChatMessage";
import { useQuoteTarget } from "../quoteTarget";
import { ContentBlockType, MessageRole, StreamingState, type Message } from "../../../types/chat";
import { SurfaceProvider } from "../../../lib/surfaceContext";

vi.mock("@/lib/analytics", () => ({ trackEvent: vi.fn() }));
vi.mock("../../../store/chatStoreHooks", () => ({
  useActiveChatId: () => "chat-1",
  useChatIdOrActive: (chatId?: string | null) => chatId || "chat-1",
  useToolResultsByCallId: () => ({}),
  useToolCallStates: () => new Map(),
  useChat: () => ({ worktreeId: "worktree-1" }),
  useChatMessages: () => [],
  useStreamingMessages: () => [],
}));
vi.mock("../../../store/projectStore", () => ({ useProjectStore: () => ({ id: "project-1" }) }));
vi.mock("../../../store/chatStore", () => ({
  useChatStore: { getState: () => ({ branchChat: vi.fn() }) },
  canRetryFailedSend: () => false,
  failedSendRecipients: () => [],
}));
vi.mock("../../../api/client", () => ({ api: {} }));
vi.mock("../../../lib/open-link", () => ({ openLink: vi.fn() }));
vi.mock("../../../lib/tabSwitchProfiler", () => ({ tabSwitchProfiler: { isEnabled: () => false } }));
vi.mock("../BranchOptionsMenu", () => ({ BranchOptionsMenu: () => null }));
vi.mock("../BranchToWorktreeModal", () => ({ BranchToWorktreeModal: () => null }));
vi.mock("../BranchToExistingWorktreeModal", () => ({ BranchToExistingWorktreeModal: () => null }));

function message(role: MessageRole, content: string): Message {
  return {
    id: "msg-1",
    chatId: "chat-1",
    seq: BigInt(1),
    thread: "chat-1",
    role,
    streamingState: StreamingState.COMPLETE,
    contentBlocks: [{ id: "b0", index: 0, type: ContentBlockType.TEXT, content }],
    createdAt: "2024-01-01T00:00:00.000Z",
    updatedAt: "2024-01-01T00:00:00.000Z",
    sequenceNumber: BigInt(1),
  } as Message;
}

function Composer() {
  const [text, setText] = useState("");
  const ref = useRef<HTMLTextAreaElement>(null);
  useQuoteTarget({ chatId: "chat-1", textarea: ref, text, write: setText });
  return <textarea ref={ref} aria-label="Message" value={text} onChange={(e) => setText(e.target.value)} />;
}

const ANSWER = "Before\n\n```go\na := 1\nb := 2\n```\n\nAfter";

const field = () => screen.getByRole<HTMLTextAreaElement>("textbox", { name: "Message text" });
const composer = () => screen.getByLabelText<HTMLTextAreaElement>("Message");

function pick(from: string, to: string) {
  const { value } = field();
  field().setSelectionRange(value.indexOf(from), value.indexOf(to) + to.length);
  // What a browser sends for any selection. fireEvent.select adds a keyup, which a phone's handles never send.
  fireEvent(field(), new Event("selectionchange", { bubbles: true }));
}

describe("Reply to part", () => {
  it("quotes what was picked in the message's own text, code as code", async () => {
    render(
      <>
        <ChatMessage message={message(MessageRole.ASSISTANT, ANSWER)} chatId="chat-1" isLatestMessage />
        <Composer />
      </>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Reply to part of message" }));
    const dialog = screen.getByRole("dialog", { name: "Reply to part of this message" });
    expect(field()).toHaveAttribute("readonly");
    expect(field()).toHaveValue(ANSWER);

    pick("b :=", "2");
    fireEvent.click(within(dialog).getByRole("button", { name: "Reply with selection" }));

    expect(screen.queryByRole("dialog")).toBeNull();
    expect(composer()).toHaveValue("> ```go\n> b := 2\n> ```\n\n");
    await waitFor(() => expect(composer()).toHaveFocus());
  });

  it("quotes the whole message when nothing is picked", () => {
    render(
      <>
        <ChatMessage message={message(MessageRole.USER, "My own words")} chatId="chat-1" isLatestMessage />
        <Composer />
      </>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Reply to part of message" }));
    fireEvent.click(screen.getByRole("button", { name: "Reply with whole message" }));
    expect(composer()).toHaveValue("> My own words\n\n");
  });

  it("is not offered where there is no composer", () => {
    render(<ChatMessage message={message(MessageRole.ASSISTANT, ANSWER)} chatId="chat-1" isLatestMessage />);
    expect(screen.getByRole("button", { name: "Copy message" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Reply to part of message" })).toBeNull();
  });

  it("is in the phone's actions sheet", async () => {
    render(
      <SurfaceProvider surface="mobile">
        <ChatMessage message={message(MessageRole.ASSISTANT, ANSWER)} chatId="chat-1" isLatestMessage />
        <Composer />
      </SurfaceProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Message actions" }));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Reply to part" })));
    expect(await screen.findByRole("dialog", { name: "Reply to part of this message" })).toBeInTheDocument();
  });
});

describe("a sent message with a quote", () => {
  const SENT = "> The check runs in\n>\n> ```go\n> func read()\n> ```\n\n**Can** it say the line?";
  const writeText = vi.fn(async () => {});
  beforeEach(() => {
    writeText.mockClear();
    Object.defineProperty(navigator, "clipboard", { value: { writeText }, configurable: true });
  });

  it("shows the quote as a quote and the rest as typed", () => {
    render(<ChatMessage message={message(MessageRole.USER, SENT)} chatId="chat-1" isLatestMessage />);
    const bubble = document.querySelector(".user-message-content")!;
    expect(bubble.querySelector("blockquote")).toHaveTextContent("The check runs in");
    expect(bubble.querySelector("blockquote pre")).toHaveTextContent("func read()");
    expect(bubble).toHaveTextContent("**Can** it say the line?");
    expect(bubble).not.toHaveTextContent("> The check");
  });

  it("copies the text exactly as it was sent", async () => {
    render(<ChatMessage message={message(MessageRole.USER, SENT)} chatId="chat-1" isLatestMessage />);
    fireEvent.click(screen.getByRole("button", { name: "Copy message" }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(SENT));
  });

  it("leaves a > in a fenced code block alone", () => {
    render(<ChatMessage message={message(MessageRole.USER, "```sh\n> prompt\n```")} chatId="chat-1" isLatestMessage />);
    const bubble = document.querySelector(".user-message-content")!;
    expect(bubble.querySelector("blockquote")).toBeNull();
    expect(bubble).toHaveTextContent("> prompt");
  });

  it("neither renders raw HTML nor loads an image from a quote", () => {
    render(
      <ChatMessage message={message(MessageRole.USER, '> ![x](https://example.com/x.png) <img src="https://example.com/y.png">')} chatId="chat-1" isLatestMessage />,
    );
    expect(document.querySelector(".user-message-content blockquote")).toBeInTheDocument();
    expect(document.querySelector("img")).toBeNull();
  });
});
