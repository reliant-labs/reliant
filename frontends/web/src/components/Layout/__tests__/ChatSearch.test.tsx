/**
 * ChatSearch (Cmd+E / Cmd+F) says what it could not do instead of passing a
 * failure off as "nothing found": history rows carry no message count (the
 * search has none), a failed server search says its hits are title matches
 * only, and "current" mode that could not read the chat offers a retry.
 */
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { MessageRole, ContentBlockType, DisplayStyle } from "../../../gen/reliant/v1/chat_pb";

const chatSearch = vi.hoisted(() => ({
  results: [] as { chatId: string; title: string; updatedAt: string }[],
  isLoading: false,
  titleOnly: false,
  listFailed: false,
  retry: vi.fn(),
  retrying: false,
}));
const listMessages = vi.hoisted(() => vi.fn());

vi.mock("../../../hooks/chat-pull-queries", () => ({ useChatSearch: () => chatSearch }));
vi.mock("../../../hooks/chat-queries", () => ({
  resolveChat: vi.fn(),
  useChat: () => ({ data: { id: "chat-1", title: "Open chat" } }),
  useChatListWithWorkspaces: () => ({ data: { chats: [] } }),
}));
vi.mock("../../../hooks/chat-actions", () => ({ listMessages }));
vi.mock("../../../hooks/project-group-queries", () => ({ useProjectGroups: () => ({ groups: [], available: true }) }));
vi.mock("../../../store/chatStore", () => ({
  useChatStore: (select: (s: { activeChatId: string }) => unknown) => select({ activeChatId: "chat-1" }),
}));
vi.mock("../../../store/openChat", () => ({ openChat: vi.fn() }));
vi.mock("../../../hooks/useFocusManager", () => ({ focusChatInput: vi.fn() }));
vi.mock("../../../lib/scrollToMessage", () => ({ requestScrollToMessage: vi.fn() }));
vi.mock("../../../lib/toast-manager", () => ({ toast: { error: vi.fn() } }));

const { ChatSearch } = await import("../ChatSearch");

function message(id: string, text: string) {
  return {
    id,
    role: MessageRole.USER,
    createdAt: "2024-01-01T00:00:00Z",
    contentBlocks: [{ type: ContentBlockType.TEXT, content: text }],
  };
}

/** Types into the search box and lets the 300ms debounce fire. */
async function type(text: string) {
  fireEvent.change(screen.getByRole("textbox"), { target: { value: text } });
  await act(async () => {
    await vi.advanceTimersByTimeAsync(350);
  });
}

beforeEach(() => {
  // jsdom has no layout: the highlighted row scrolls itself into view.
  Element.prototype.scrollIntoView = vi.fn();
  vi.useFakeTimers();
  chatSearch.results = [{ chatId: "c1", title: "Deploy app", updatedAt: new Date().toISOString() }];
  chatSearch.titleOnly = false;
  chatSearch.listFailed = false;
  listMessages.mockReset();
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

describe("ChatSearch history", () => {
  it("shows no message count, which the search does not have", () => {
    render(<ChatSearch isOpen initialMode="history" />);
    expect(screen.getByText("Deploy app")).toBeInTheDocument();
    expect(screen.queryByText(/messages$/)).not.toBeInTheDocument();
    expect(screen.queryByText(/title matches only/i)).not.toBeInTheDocument();
  });

  it("says the list could not be read, with a Retry, rather than that there are no chats", () => {
    chatSearch.results = [];
    chatSearch.listFailed = true;
    render(<ChatSearch isOpen initialMode="history" />);
    expect(screen.getByRole("alert")).toHaveTextContent("Couldn't load your chats");
    expect(screen.queryByText("No recent chats")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(chatSearch.retry).toHaveBeenCalled();
  });

  it("says the hits are title matches only when the server search failed", () => {
    chatSearch.titleOnly = true;
    render(<ChatSearch isOpen initialMode="history" />);
    expect(screen.getByRole("status")).toHaveTextContent("Showing title matches only; full search didn't respond.");
    expect(screen.getByText("Deploy app")).toBeInTheDocument();
  });
});

describe("ChatSearch current chat", () => {
  it("finds a message in the open chat", async () => {
    listMessages.mockResolvedValue({ messages: [message("m1", "the deploy failed")] });
    render(<ChatSearch isOpen initialMode="current" />);
    await type("deploy");
    expect(screen.getByText("deploy")).toBeInTheDocument();
    expect(screen.queryByText(/couldn't load/i)).not.toBeInTheDocument();
  });

  it("does not match a message the transcript hides, which has nowhere to go", async () => {
    listMessages.mockResolvedValue({
      messages: [{ ...message("hidden", "deploy context"), displayStyle: DisplayStyle.HIDDEN }, message("m1", "the deploy failed")],
    });
    render(<ChatSearch isOpen initialMode="current" />);
    await type("deploy");
    expect(screen.getByText(/failed/)).toBeInTheDocument();
    expect(screen.queryByText(/context/)).not.toBeInTheDocument();
  });

  it("says it could not load the chat, not that nothing matched, and retries", async () => {
    listMessages.mockRejectedValueOnce(new Error("deadline exceeded"));
    render(<ChatSearch isOpen initialMode="current" />);
    await type("deploy");
    expect(screen.getByRole("alert")).toHaveTextContent("Couldn't load this chat's messages");
    expect(screen.queryByText(/no messages found/i)).not.toBeInTheDocument();

    listMessages.mockResolvedValueOnce({ messages: [message("m1", "the deploy failed")] });
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    });
    expect(listMessages).toHaveBeenCalledTimes(2);
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(screen.getByText("deploy")).toBeInTheDocument();
  });
});
