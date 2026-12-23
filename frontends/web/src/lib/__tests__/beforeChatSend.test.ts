// Copyright (c) 2026 Reliant Labs

import { afterEach, describe, expect, it, vi } from "vitest";
import { beforeChatSend, onBeforeChatSend } from "../beforeChatSend";

afterEach(() => vi.useRealTimers());

describe("beforeChatSend", () => {
  it("waits for what must be saved first, and a failed save does not stop the message", async () => {
    const order: string[] = [];
    const offs = [
      onBeforeChatSend(async (id) => {
        await Promise.resolve();
        order.push(`saved ${id}`);
      }),
      onBeforeChatSend(async () => Promise.reject(new Error("offline"))),
    ];
    await beforeChatSend("c1");
    order.push("sent");
    expect(order).toEqual(["saved c1", "sent"]);
    offs.forEach((off) => off());
  });

  it("a save that hangs holds the message only so long", async () => {
    vi.useFakeTimers();
    const off = onBeforeChatSend(() => new Promise(() => undefined));
    let sent = false;
    void beforeChatSend("c1").then(() => (sent = true));
    await vi.advanceTimersByTimeAsync(4_000);
    expect(sent).toBe(false);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(sent).toBe(true);
    off();
  });
});
