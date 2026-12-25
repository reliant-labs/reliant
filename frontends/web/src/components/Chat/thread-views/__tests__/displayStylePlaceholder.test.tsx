/**
 * A message update can carry a message's place in the order alone: its id,
 * role, thread and sequence with display_style HIDDEN, and no blocks
 * (messageproto.ViewerMessageUpdate). Decoded as the stream decodes it, the
 * timeline gives it no row.
 */

import { create } from "@bufbuild/protobuf";
import { decodeChatUpdate } from "@reliantlabs/sdk/client";
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { DisplayStyle } from "../../../../gen/reliant/v1/chat_pb";
import { ChatUpdateDataSchema, ChatUpdateType } from "../../../../gen/reliant/v1/streaming_pb";
import type { Message } from "../../../../types/chat";
import { InterleavedTimeline } from "../InterleavedTimeline";

class ResizeObserverStub {
  observe() {}
  unobserve() {}
  disconnect() {}
}
globalThis.ResizeObserver ??= ResizeObserverStub as unknown as typeof ResizeObserver;

vi.mock("../../../../store/threadActivityStore", () => ({
  useActiveThreads: () => [],
}));

vi.mock("../../ChatMessage", () => ({
  ChatMessage: ({ message }: { message: Message }) => <div data-testid="row">{message.id}</div>,
}));

vi.mock("@tanstack/react-virtual", () => ({
  useVirtualizer: (options: { count: number }) => ({
    getVirtualItems: () =>
      Array.from({ length: options.count }, (_, index) => ({ index, key: index, start: 0, end: 0, size: 0, lane: 0 })),
    getTotalSize: () => 0,
    measureElement: () => {},
    containerRef: () => {},
    scrollToIndex: () => {},
    scrollToEnd: () => {},
  }),
}));

/** The message in a stream's update whose data_json is `payload`. */
function decoded(payload: Record<string, unknown>): Message {
  const update = decodeChatUpdate(
    create(ChatUpdateDataSchema, {
      updateType: ChatUpdateType.MESSAGE,
      sequenceNumber: 1n,
      dataJson: JSON.stringify({ message: payload }),
    }),
  );
  if (update?.update_type !== "message" || !("message" in update)) throw new Error("not a message update");
  return update.message as unknown as Message;
}

const place = (id: string, seq: number) => ({
  update_type: "message",
  id,
  role: 1,
  thread: "chat-1",
  seq,
  ordinal: seq,
  created_at: `2026-01-01T00:00:0${seq}Z`,
  updated_at: `2026-01-01T00:00:0${seq}Z`,
});

describe("a message update without the message", () => {
  it("decodes to a HIDDEN message and gets no row", () => {
    const placeholder = decoded({ ...place("placeholder", 1), display_style: DisplayStyle.HIDDEN });
    expect(placeholder.id).toBe("placeholder");
    expect(placeholder.displayStyle).toBe(DisplayStyle.HIDDEN);

    const shown = decoded({ ...place("shown", 2), content_blocks: [{ id: "b", type: 1, content: "hello" }] });
    render(<InterleavedTimeline messages={[placeholder, shown]} chatId="chat-1" isStreaming={false} />);

    expect(screen.getAllByTestId("row").map((row) => row.textContent)).toEqual(["shown"]);
  });
});
