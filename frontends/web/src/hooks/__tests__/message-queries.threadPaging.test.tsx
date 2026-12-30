import { act, renderHook, waitFor } from "@testing-library/react";
import { QueryClientProvider } from "@tanstack/react-query";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ReactNode } from "react";
import type { Message } from "../../api/client";
import { MessageRole, StreamingState } from "../../gen/reliant/v1/chat_pb";
import { setTransport } from "../../lib/connect";
import { queryClient } from "../../lib/query-client";
import { mockTransport } from "../../lib/test-utils";
import {
  clearAllMessagesCache,
  DEFAULT_RECENT_MESSAGES,
  fanOutMessagesToThreadCaches,
  OLDER_MESSAGES_PAGE_SIZE,
  useThreadMessages,
} from "../message-queries";

// A sub-agent's thread opens on its newest page and pages back from there: read
// whole, a long one outlasted the RPC's deadline. Only the network is stubbed.

const CHAT = "c-thread-paging";
const THREAD = "t-1";
const listMessages = vi.fn();

function msg(seq: number): Message {
  return {
    id: `m${seq}`,
    chatId: CHAT,
    role: MessageRole.ASSISTANT,
    contentBlocks: [],
    createdAt: "2026-01-01T00:00:00.000Z",
    updatedAt: "2026-01-01T00:00:00.000Z",
    streamingState: StreamingState.COMPLETE,
    seq: BigInt(seq),
    thread: THREAD,
    sequenceNumber: 0n,
    attachments: [],
  } as unknown as Message;
}

function page(seqs: number[], hasMore: boolean) {
  return { messages: seqs.map(msg), hasMore, oldestSeq: BigInt(seqs[0] ?? 0) };
}

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
);

async function open(first: ReturnType<typeof page>) {
  listMessages.mockResolvedValueOnce(first);
  const { result } = renderHook(() => useThreadMessages(CHAT, THREAD), { wrapper });
  await waitFor(() => expect(result.current.isPending).toBe(false));
  return { ids: () => result.current.data?.map((m) => m.id), result };
}

beforeEach(() => {
  clearAllMessagesCache();
  listMessages.mockReset();
  setTransport(mockTransport({ "ChatService.ListMessages": (req: unknown) => listMessages(req) }));
});

afterEach(() => setTransport(null));

describe("useThreadMessages paging", () => {
  it("opens on the newest page, then pages back to the thread's start", async () => {
    const { ids, result } = await open(page([30, 40], true));
    expect(listMessages.mock.calls[0][0]).toMatchObject({ threadId: THREAD, recent: DEFAULT_RECENT_MESSAGES });
    expect(result.current.hasOlder).toBe(true);

    listMessages.mockResolvedValueOnce(page([10, 20], false));
    act(() => result.current.loadOlder());
    await waitFor(() => expect(ids()).toEqual(["m10", "m20", "m30", "m40"]));

    expect(listMessages.mock.calls[1][0]).toMatchObject({
      threadId: THREAD,
      beforeSeq: 30n,
      recent: OLDER_MESSAGES_PAGE_SIZE,
    });
    expect(result.current.hasOlder).toBe(false);
    expect(result.current.isLoadingOlder).toBe(false);

    act(() => result.current.loadOlder());
    expect(listMessages).toHaveBeenCalledTimes(2);
  });

  it("reads one page at a time, and keeps what streams in meanwhile", async () => {
    const { ids, result } = await open(page([30], true));
    let answer!: (value: unknown) => void;
    listMessages.mockReturnValueOnce(new Promise((resolve) => (answer = resolve)));

    act(() => {
      result.current.loadOlder();
      result.current.loadOlder();
    });
    await waitFor(() => expect(result.current.isLoadingOlder).toBe(true));
    act(() => fanOutMessagesToThreadCaches(CHAT, [msg(50)]));
    await act(async () => answer(page([20], true)));

    await waitFor(() => expect(ids()).toEqual(["m20", "m30", "m50"]));
    expect(listMessages).toHaveBeenCalledTimes(2);
  });

  it("leaves a replayed message below the cursor to scroll-back", async () => {
    const { ids } = await open(page([30], true));

    act(() => fanOutMessagesToThreadCaches(CHAT, [msg(5), msg(40)]));

    await waitFor(() => expect(ids()).toEqual(["m30", "m40"]));
  });

  it("can try a failed page again", async () => {
    const { ids, result } = await open(page([30], true));
    listMessages.mockRejectedValueOnce(new Error("network"));
    act(() => result.current.loadOlder());
    await waitFor(() => expect(listMessages).toHaveBeenCalledTimes(2));
    await waitFor(() => expect(result.current.isLoadingOlder).toBe(false));
    expect(result.current.hasOlder).toBe(true);

    listMessages.mockResolvedValueOnce(page([20], false));
    act(() => result.current.loadOlder());
    await waitFor(() => expect(ids()).toEqual(["m20", "m30"]));
  });

  it("stops at a page that does not move the cursor", async () => {
    const { result } = await open(page([30], true));
    listMessages.mockResolvedValueOnce(page([], true));

    act(() => result.current.loadOlder());

    await waitFor(() => expect(result.current.hasOlder).toBe(false));
  });
});
