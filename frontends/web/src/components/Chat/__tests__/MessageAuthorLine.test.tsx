/**
 * The author's name over a human message (chat-collaboration.md §6.5):
 * nothing while only the owner writes in a chat, and each human message
 * named once a second person does, from the org roster, the name recorded at
 * send time, or "You".
 */

import { render, screen } from "@testing-library/react";
import { act } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { MessageRole } from "../../../gen/reliant/v1/chat_pb";
import type { Message } from "../../../api/client";
import { messageKeys, type MessageListResult } from "../../../hooks/message-queries";
import { queryClient } from "../../../lib/query-client";
import { useActiveOrgStore } from "../../../store/activeOrgStore";

const CHAT = "chat-authors";

vi.mock("@/store/chatStoreHooks", () => ({
  useChat: () => ({ id: CHAT, userId: "u-alex", orgId: "org-1" }),
}));
vi.mock("@/hooks/sharing-queries", () => ({
  useOrgMemberDisplayNames: () => new Map([["u-alex", "Alex"], ["u-dana", "Dana"]]),
}));

const { MessageAuthorLine } = await import("../MessageAuthorLine");

const user = (id: string, authorUserId?: string, authorName?: string) =>
  ({ id, chatId: CHAT, role: MessageRole.USER, contentBlocks: [], authorUserId, authorName }) as unknown as Message;

function seed(messages: Message[]) {
  act(() => {
    queryClient.setQueryData<MessageListResult>(messageKeys.list(CHAT), { messages, total: messages.length, hasMore: false, oldestSeq: 0 });
  });
}

beforeEach(() => useActiveOrgStore.setState({ userId: "u-sam" }));
afterEach(() => queryClient.removeQueries({ queryKey: messageKeys.list(CHAT) }));

describe("MessageAuthorLine", () => {
  it("shows nothing in a chat only its owner writes in", () => {
    const owner = user("m1");
    seed([owner, user("m2")]);
    render(<MessageAuthorLine chatId={CHAT} message={owner} />);
    expect(screen.queryByTestId("message-author")).toBeNull();
  });

  it("names each human message once a member writes beside the owner", () => {
    const owner = user("m1");
    const dana = user("m2", "u-dana", "Dana at send time");
    const gone = user("m3", "u-gil", "Gil");
    seed([owner, dana, gone]);
    render(
      <>
        <MessageAuthorLine chatId={CHAT} message={owner} />
        <MessageAuthorLine chatId={CHAT} message={dana} />
        <MessageAuthorLine chatId={CHAT} message={gone} />
      </>,
    );
    expect(screen.getAllByTestId("message-author").map((el) => el.textContent)).toEqual(["Alex", "Dana", "Gil"]);
  });

  it("says You over the reader's own messages", () => {
    useActiveOrgStore.setState({ userId: "u-dana" });
    const dana = user("m2", "u-dana");
    seed([user("m1"), dana]);
    render(<MessageAuthorLine chatId={CHAT} message={dana} />);
    expect(screen.getByTestId("message-author")).toHaveTextContent("You");
  });

  it("appears when the second author's message arrives", async () => {
    const owner = user("m1");
    seed([owner]);
    render(<MessageAuthorLine chatId={CHAT} message={owner} />);
    expect(screen.queryByTestId("message-author")).toBeNull();
    seed([owner, user("m2", "u-dana")]);
    // React Query tells its observers on a zero-delay timer.
    expect(await screen.findByTestId("message-author")).toHaveTextContent("Alex");
  });
});
