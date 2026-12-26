import { afterEach, describe, expect, it, vi } from "vitest";

// A phone asks for a smaller snapshot (StreamChatUpdatesRequest
// .snapshot_messages): it is the one large response of a chat open, and on a
// slow link the whole wait. Everything else takes the server's window.

type Request = { chatId: string; snapshotMessages?: number };

const requests: Request[] = [];

vi.mock("../../lib/connect", () => ({
  connectClient: () => ({
    streamChatUpdates: (request: Request) => {
      requests.push(request);
      return {
        async *[Symbol.asyncIterator]() {
          await new Promise(() => undefined);
          yield undefined;
        },
      };
    },
  }),
}));

import { ChatStreamingService, MOBILE_SNAPSHOT_MESSAGES } from "../chat-streaming-grpc";

function openAt(path: string): number | undefined {
  window.history.replaceState(null, "", path);
  const service = new ChatStreamingService({ onChatUpdate: vi.fn(), onChatSnapshot: vi.fn() });
  service.subscribeToChat("aaaaaaaa-1111-2222-3333-444444444444");
  service.stop();
  return requests.at(-1)?.snapshotMessages;
}

afterEach(() => {
  requests.length = 0;
  window.history.replaceState(null, "", "/");
});

describe("the chat stream's snapshot window", () => {
  it("is smaller on the mobile surface", () => {
    expect(openAt("/m/chats/aaaaaaaa-1111-2222-3333-444444444444")).toBe(MOBILE_SNAPSHOT_MESSAGES);
  });

  it("is the server's own elsewhere", () => {
    expect(openAt("/c/aaaaaaaa-1111-2222-3333-444444444444")).toBe(0);
  });
});
