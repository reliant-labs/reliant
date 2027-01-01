/**
 * A chat member's composer (MemberComposer; control-plane
 * docs/design/chat-collaboration.md §5.2, §5.3, §7, §8): what it sends, what
 * it says when the server refuses, and that the person's text survives every
 * refusal. Answering the agent's question goes through the same rules.
 */

import { act, fireEvent, screen, waitFor } from "@testing-library/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { ChatAccessLevel } from "../../../gen/reliant/v1/chat_pb";
import type { Chat } from "../../../api/client";
import { chatKeys } from "../../../hooks/chat-queries";
import { questionServiceKeys } from "../../../hooks/question-service-hooks_gen";
import { queryClient } from "../../../lib/query-client";
import { renderWithQuery } from "../../../test/renderWithQuery";
import { quoteInComposer } from "../quoteTarget";

const store = vi.hoisted(() => ({ sendAsMember: vi.fn() }));
const questions = vi.hoisted(() => ({
  pending: [] as unknown[],
  answer: vi.fn(),
}));

vi.mock("@/store/chatStore", () => ({
  useChatStore: Object.assign(vi.fn(), { getState: () => store, subscribe: () => () => {} }),
}));
vi.mock("@/hooks/question-queries", async () => {
  const actual = await vi.importActual<typeof import("@/hooks/question-queries")>("@/hooks/question-queries");
  return {
    ...actual,
    usePendingQuestions: () => ({ data: { questions: questions.pending } }),
    answerQuestion: (...args: unknown[]) => questions.answer(...args),
  };
});

const { MemberComposer, memberDisclosure } = await import("../MemberComposer");

const CHAT = {
  id: "chat-1",
  userId: "u-alex",
  orgId: "org-1",
  workflowId: "chat-1",
  viewerAccess: true,
  accessLevel: ChatAccessLevel.REPLY,
} as unknown as Chat;

const refused = (message: string, code: Code, reason?: string) =>
  new ConnectError(message, code, reason ? new Headers({ "x-forge-error-reason": reason }) : undefined);

function type(text: string) {
  fireEvent.change(screen.getByRole("textbox"), { target: { value: text } });
}

beforeEach(() => {
  store.sendAsMember.mockReset();
  questions.pending = [];
  questions.answer.mockReset();
});

describe("MemberComposer: sending", () => {
  it("sends the text alone, to the thread in view, and clears the box", async () => {
    store.sendAsMember.mockResolvedValue({ messageId: "m-derived", queued: false });
    const onSent = vi.fn();
    renderWithQuery(<MemberComposer chat={CHAT} selectedThreadId="thread-side" onSent={onSent} />);
    type("check the flaky test");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    await waitFor(() => expect(onSent).toHaveBeenCalled());
    const [chatId, text, options] = store.sendAsMember.mock.calls[0];
    expect(chatId).toBe("chat-1");
    expect(text).toBe("check the flaky test");
    expect(Object.keys(options).sort()).toEqual(["authorUserId", "clientMessageId", "targetThread"]);
    expect(options.targetThread).toBe("thread-side");
    expect(screen.getByRole("textbox")).toHaveValue("");
  });

  it("says whose agent the message reaches, in the owner's name when known", () => {
    expect(memberDisclosure("Alex")).toBe("Your messages go to Alex's agent and run on their machine with their access.");
    expect(memberDisclosure(undefined)).toBe("Your messages go to the owner's agent and run on their machine with their access.");
  });

  it.each([
    ["chat_personally_funded", Code.FailedPrecondition, "this chat runs on Alex's own AI account, so only they can send to it until it is back on the organization's accounts"],
    ["reply_queue_full", Code.ResourceExhausted, "you already have 20 messages waiting in this chat; send again once the agent has read them"],
    ["needs_manage", Code.PermissionDenied, "a reply to someone else's chat carries text and attachments only"],
  ])("keeps the text and shows why when the server refuses (%s)", async (reason, code, words) => {
    store.sendAsMember.mockRejectedValue(refused(words, code, reason));
    renderWithQuery(<MemberComposer chat={CHAT} />);
    type("my reply");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    const alert = await screen.findByTestId("member-send-error");
    expect(alert.textContent?.toLowerCase()).toContain(words.slice(0, 30).toLowerCase());
    expect(screen.getByRole("textbox")).toHaveValue("my reply");
  });

  it("when the chat cannot take the send just now, keeps the text, says to send again, and sends it again as the same message", async () => {
    store.sendAsMember
      .mockRejectedValueOnce(refused("this chat cannot take a member's message right now; try again", Code.Unavailable))
      .mockResolvedValueOnce({ messageId: "m-derived", queued: true });
    const onSent = vi.fn();
    renderWithQuery(<MemberComposer chat={CHAT} onSent={onSent} />);
    type("one more thing");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    expect(await screen.findByTestId("member-send-error")).toHaveTextContent(
      "The chat couldn't take your message just now. Nothing was sent; try sending it again.",
    );
    expect(screen.getByRole("textbox")).toHaveValue("one more thing");

    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => expect(onSent).toHaveBeenCalled());
    const [first, second] = store.sendAsMember.mock.calls.map((call) => call[2].clientMessageId);
    expect(second).toBe(first);
    expect(screen.queryByTestId("member-send-error")).not.toBeInTheDocument();
    expect(screen.getByRole("textbox")).toHaveValue("");
  });

  it("sends changed text as a new message after a failure", async () => {
    store.sendAsMember.mockRejectedValueOnce(refused("busy", Code.Unavailable)).mockResolvedValueOnce({ messageId: "m2", queued: false });
    renderWithQuery(<MemberComposer chat={CHAT} />);
    type("first try");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await screen.findByTestId("member-send-error");
    type("first try, reworded");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));
    await waitFor(() => expect(store.sendAsMember).toHaveBeenCalledTimes(2));
    const [first, second] = store.sendAsMember.mock.calls.map((call) => call[2].clientMessageId);
    expect(second).not.toBe(first);
  });

  it("reads NOT_FOUND as access lost: keeps the text and re-reads the chat", async () => {
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    store.sendAsMember.mockRejectedValue(refused("chat not found", Code.NotFound));
    renderWithQuery(<MemberComposer chat={CHAT} />);
    type("still there?");
    fireEvent.click(screen.getByRole("button", { name: "Send message" }));

    expect(await screen.findByTestId("member-send-error")).toHaveTextContent("You can no longer send messages in this chat.");
    expect(screen.getByRole("textbox")).toHaveValue("still there?");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: chatKeys.detail("chat-1") });
    invalidate.mockRestore();
  });
});

describe("MemberComposer: the agent's question", () => {
  beforeEach(() => {
    questions.pending = [
      {
        questionId: "q-1",
        chatId: "chat-1",
        threadId: "chat-1",
        status: "pending",
        metadata: JSON.stringify({ type: "ask_user", questions: [{ question: "Which branch?", options: [{ label: "main" }, { label: "dev" }] }] }),
      },
    ];
  });

  async function pickAndSubmit() {
    fireEvent.click(await screen.findByText("main"));
    fireEvent.click(screen.getByRole("button", { name: "Submit" }));
  }

  it("answers as the member", async () => {
    questions.answer.mockResolvedValue(undefined);
    renderWithQuery(<MemberComposer chat={CHAT} />);
    expect(screen.getByText("Which branch?")).toBeInTheDocument();
    await pickAndSubmit();
    await waitFor(() => expect(questions.answer).toHaveBeenCalled());
    expect(questions.answer.mock.calls[0][1]).toBe("q-1");
  });

  it("says plainly that someone else answered first, and re-reads the question", async () => {
    const invalidate = vi.spyOn(queryClient, "invalidateQueries");
    questions.answer.mockRejectedValue(refused("question already resolved", Code.FailedPrecondition));
    renderWithQuery(<MemberComposer chat={CHAT} />);
    await pickAndSubmit();

    expect(await screen.findByTestId("member-answer-error")).toHaveTextContent("Someone else answered this question first.");
    expect(invalidate).toHaveBeenCalledWith({ queryKey: questionServiceKeys.all });
    invalidate.mockRestore();
  });

  it("shows the owner's name when a personally funded chat refuses the answer", async () => {
    questions.answer.mockRejectedValue(
      refused("this chat runs on Alex's own AI account, so only they can send to it", Code.FailedPrecondition, "chat_personally_funded"),
    );
    renderWithQuery(<MemberComposer chat={CHAT} />);
    await pickAndSubmit();
    expect(await screen.findByTestId("member-answer-error")).toHaveTextContent("Alex's own AI account");
  });
});

describe("MemberComposer: a reply's quote", () => {
  it("goes below what is typed", () => {
    renderWithQuery(<MemberComposer chat={CHAT} />);
    type("Typed so far");
    act(() => void quoteInComposer("chat-1", "one"));
    expect(screen.getByRole("textbox")).toHaveValue("Typed so far\n\n> one\n\n");
  });
});
