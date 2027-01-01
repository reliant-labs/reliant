import { expect, it, jest } from "@jest/globals";
import { openConversation } from "../src/lib/chats";

const mockChat = jest.fn();
jest.mock("@reliantlabs/sdk/client", () => ({
  createAttemptIds: () => ({}),
  createReliantClient: () => ({ chat: mockChat }),
}));
jest.mock("expo-crypto", () => ({ randomUUID: () => "id" }));
jest.mock("../src/lib/connect", () => ({
  connectClient: () => ({}),
  transportForIdentity: () => ({}),
}));

it("opens native conversations with the mobile snapshot window", () => {
  openConversation("chat-1");
  expect(mockChat).toHaveBeenCalledTimes(1);
  const options = mockChat.mock.calls[0]![0] as { chatId: string; snapshotMessages: () => number };
  expect(options.chatId).toBe("chat-1");
  expect(options.snapshotMessages()).toBe(60);
});
