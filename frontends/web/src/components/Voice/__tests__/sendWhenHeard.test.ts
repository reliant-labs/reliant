// Copyright (c) 2026 Reliant Labs

/** A message sent before the chat's agent listens is sent again, as the same message, while the run is going. */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";
import { MessageRole, SendMessageResponseSchema, WorkflowState } from "../../../gen/reliant/v1/chat_pb";
import { sendWhenHeard } from "../sendWhenHeard";

const refusal = (reason: string) => new ConnectError("not delivered: words that may change", Code.FailedPrecondition, { "x-forge-error-reason": reason });
const notListening = () => refusal("run_no_listening_agent");

/** A chat whose agent listens from the `heardFrom`th attempt; like the server, a refusal writes nothing and an id is one message. */
function setup(opts: { heardFrom?: number; state?: () => WorkflowState; refuse?: () => Error } = {}) {
  const messages = new Map<string, string>();
  const ids: string[] = [];
  let clock = 0;
  const sendMessage = vi.fn(async (req: { clientMessageId?: string; messages?: Array<{ content?: string }> }) => {
    ids.push(req.clientMessageId!);
    if (ids.length < (opts.heardFrom ?? 1)) throw (opts.refuse ?? notListening)();
    messages.set(req.clientMessageId!, req.messages![0].content!);
    return create(SendMessageResponseSchema, { messageId: req.clientMessageId });
  });
  const getChat = vi.fn(async () => ({ chat: { workflowState: (opts.state ?? (() => WorkflowState.ACTIVE))() } }));
  const send = () =>
    sendWhenHeard({ sendMessage, getChat } as unknown as Parameters<typeof sendWhenHeard>[0], { chatId: "c1", clientMessageId: "id-1", messages: [{ role: MessageRole.USER, content: "go" }] }, {
      deadline: 5_000,
      now: () => clock,
      sleep: async (ms) => void (clock += ms),
    });
  return { send, messages, ids, getChat, elapsed: () => clock };
}

describe("sendWhenHeard", () => {
  it("a run still starting: sent again as the same message until its agent listens, so there is one", async () => {
    const s = setup({ heardFrom: 4 });
    expect((await s.send()).messageId).toBe("id-1");
    expect(s.ids).toEqual(["id-1", "id-1", "id-1", "id-1"]);
    expect([...s.messages]).toEqual([["id-1", "go"]]);
  });

  it("heard at once, it is sent once and asks nothing else", async () => {
    const s = setup();
    await s.send();
    expect(s.ids).toHaveLength(1);
    expect(s.getChat).not.toHaveBeenCalled();
  });

  it.each([WorkflowState.STOPPED, WorkflowState.PENDING])("a run that is not going (%s) is not tried again", async (state) => {
    const s = setup({ heardFrom: 2, state: () => state });
    await expect(s.send()).rejects.toThrow("not delivered");
    expect(s.ids).toHaveLength(1);
    expect(s.messages.size).toBe(0);
  });

  it("a run that stops meanwhile ends the wait", async () => {
    let looks = 0;
    const s = setup({ heardFrom: 99, state: () => (++looks < 3 ? WorkflowState.ACTIVE : WorkflowState.STOPPED) });
    await expect(s.send()).rejects.toThrow("not delivered");
    expect(s.ids).toHaveLength(3);
  });

  it("an agent that never listens is given up on at the deadline, with the server's refusal", async () => {
    const s = setup({ heardFrom: 999 });
    await expect(s.send()).rejects.toThrow("not delivered");
    expect(s.elapsed()).toBeLessThanOrEqual(5_000);
    expect(s.elapsed()).toBeGreaterThan(4_000);
    expect(s.messages.size).toBe(0);
  });

  it("an attempt whose answer was lost is made again as the same message", async () => {
    const s = setup({ heardFrom: 2, refuse: () => new ConnectError("gone", Code.Unavailable) });
    await s.send();
    expect(s.ids).toEqual(["id-1", "id-1"]);
    expect(s.messages.size).toBe(1);
    expect(s.getChat).not.toHaveBeenCalled();
  });

  it("goes by the server's reason, not its words: any other refusal is told at once", async () => {
    const s = setup({ heardFrom: 2, refuse: () => refusal("run_recipient_ambiguous") });
    await expect(s.send()).rejects.toThrow("not delivered");
    expect(s.ids).toHaveLength(1);
    expect(s.getChat).not.toHaveBeenCalled();
  });

  it("when the chat cannot be read it tries on: the deadline still ends it", async () => {
    const s = setup({ heardFrom: 2 });
    s.getChat.mockRejectedValueOnce(new Error("down"));
    await s.send();
    expect(s.messages.size).toBe(1);
  });
});
