// Copyright (c) 2026 Reliant Labs

/**
 * Work asked for on a call in an ordinary chat: one spoken request is one
 * message to the chat's own agent, however the send or the model stumbles,
 * and the voice is told what became of it.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { ChatActivity, MessageRole, SendMessageResponseSchema, WorkflowState } from "../../../gen/reliant/v1/chat_pb";
import { createHandOff, handOffMessage, type HandOffDeps } from "../handOff";

const WORK = { preset: "general", prompt: "Fix the flaky billing test.", title: "Billing test" };

/** A server that keeps its promise about client_message_id: a repeat is the same message, and starts nothing. */
function server() {
  const messages = new Map<string, string>();
  const attempts: string[] = [];
  let runs = 0;
  let busy = false;
  const sendMessage = vi.fn(async (req: { chatId?: string; clientMessageId?: string; messages?: Array<{ role?: MessageRole; content?: string }> }) => {
    const id = req.clientMessageId!;
    const content = req.messages![0].content!;
    attempts.push(id);
    if (messages.has(id) && messages.get(id) !== content) throw new ConnectError("reused", Code.AlreadyExists);
    if (!messages.has(id)) {
      messages.set(id, content);
      if (!busy) runs++;
    }
    return create(SendMessageResponseSchema, { chatId: req.chatId, messageId: id, queued: busy });
  });
  const getChat = vi.fn(async (): Promise<{ chat: { activity: ChatActivity; workflowState?: WorkflowState } }> => ({ chat: { activity: ChatActivity.RUNNING } }));
  return { messages, attempts, sendMessage, getChat, get runs() { return runs; }, setBusy: () => (busy = true) };
}

let s: ReturnType<typeof server>;
let ids = 0;
let clock = 0;
const onUndelivered = vi.fn();
const order: string[] = [];
function handOff(over: Partial<HandOffDeps> = {}) {
  return createHandOff({
    chat: s as unknown as HandOffDeps["chat"],
    chatId: async () => "own",
    beforeSend: async () => void order.push("saved"),
    onUndelivered,
    newId: () => `id-${++ids}`,
    now: () => clock,
    sleep: async (ms) => void (clock += ms),
    ...over,
  });
}
const said = (r: { content: string }) => JSON.parse(r.content) as { ok?: boolean; pending?: boolean; note?: string; error?: string };

beforeEach(() => {
  s = server();
  ids = 0;
  order.length = 0;
  onUndelivered.mockReset();
});

describe("handing work to the chat's own agent", () => {
  it("one spoken request is one message and one run, sent once what was said is saved", async () => {
    s.sendMessage.mockImplementationOnce(async () => {
      order.push("sent");
      return create(SendMessageResponseSchema, {});
    });
    expect(said(await handOff().spawn(WORK))).toMatchObject({ ok: true, note: expect.stringContaining("is on it") });
    expect(order).toEqual(["saved", "sent"]);
    expect(s.sendMessage.mock.calls[0][0]).toEqual({ chatId: "own", messages: [{ role: MessageRole.USER, content: "From a voice call: Fix the flaky billing test." }], clientMessageId: "id-1" });
  });

  it("the model asking twice for one request, one after the other or at once, sends it once", async () => {
    const h = handOff();
    const [a, b] = await Promise.all([h.spawn(WORK), h.spawn({ ...WORK, prompt: "Fix the billing test, it is flaky." })]);
    const c = await h.spawn(WORK);
    expect([a, b, c].map((r) => !!r.isError)).toEqual([false, true, true]);
    expect(said(b).error).toContain("Not sent again");
    expect([...s.messages.values()]).toEqual(["From a voice call: Fix the flaky billing test."]);
    expect(s.runs).toBe(1);
  });

  it("once the person speaks again, what they ask for is another message", async () => {
    const h = handOff();
    await h.spawn(WORK);
    h.newRequest();
    await h.spawn({ prompt: "And update the changelog." });
    expect([...s.messages.keys()]).toHaveLength(2);
  });

  it("an answer that was lost is asked for again as the same message: no second one, no second run", async () => {
    const real = s.sendMessage.getMockImplementation()!;
    s.sendMessage.mockImplementationOnce(async (req) => {
      await real(req);
      throw new ConnectError("gone", Code.Unavailable);
    });
    expect(said(await handOff().spawn(WORK)).ok).toBe(true);
    expect(s.attempts).toEqual(["id-1", "id-1"]);
    expect(s.messages.size).toBe(1);
    expect(s.runs).toBe(1);
  });

  it("refused, it says so and can be tried again in the same turn; one that had got there after all is not doubled", async () => {
    const h = handOff();
    s.sendMessage.mockRejectedValueOnce(new ConnectError("the chat is archived", Code.FailedPrecondition));
    const first = await h.spawn(WORK);
    expect(first.isError).toBe(true);
    expect(said(first).error).toContain("the chat is archived");
    expect(said(await h.spawn(WORK)).ok).toBe(true);
    expect(s.messages.size).toBe(1);

    // It landed and every answer was lost until the voice was told so; the model then words it differently.
    const again = handOff();
    const real = s.sendMessage.getMockImplementation()!;
    s.sendMessage.mockImplementation(async (req) => {
      await real(req);
      throw new ConnectError("gone", Code.Unavailable);
    });
    expect(said(await again.spawn(WORK))).toMatchObject({ ok: true, pending: true });
    s.sendMessage.mockImplementation(real);
    expect(said(await again.spawn({ prompt: "Fix that billing test" })).ok).toBe(true);
    expect(s.messages.size).toBe(2);
    expect(s.runs).toBe(2);
  });

  it("a run that has only just started does not hear it yet: sent again as the same message, so there is one; one that has ended is not tried again", async () => {
    const unheard = () => new ConnectError("not delivered", Code.FailedPrecondition, { "x-forge-error-reason": "run_no_listening_agent" });
    s.sendMessage.mockRejectedValueOnce(unheard()).mockRejectedValueOnce(unheard());
    s.getChat.mockResolvedValue({ chat: { activity: ChatActivity.RUNNING, workflowState: WorkflowState.ACTIVE } });
    expect(said(await handOff().spawn(WORK)).ok).toBe(true);
    expect(s.sendMessage.mock.calls.map(([req]) => req.clientMessageId)).toEqual(["id-1", "id-1", "id-1"]);
    expect(s.messages.size).toBe(1);

    s.sendMessage.mockClear();
    s.sendMessage.mockRejectedValueOnce(unheard());
    s.getChat.mockResolvedValue({ chat: { activity: ChatActivity.IDLE, workflowState: WorkflowState.STOPPED } });
    expect((await handOff().spawn(WORK)).isError).toBe(true);
    expect(s.sendMessage).toHaveBeenCalledTimes(1);
    expect(s.messages.size).toBe(1);
  });

  it("an answer that stays lost is not confirmed, never failed: the voice would hand it over again", async () => {
    s.sendMessage.mockRejectedValue(new ConnectError("gone", Code.Unavailable));
    const out = await handOff().spawn(WORK);
    expect(out.isError).toBeFalsy();
    expect(said(out)).toMatchObject({ ok: true, pending: true, note: expect.stringContaining("Do not send it again") });
    expect(new Set(s.sendMessage.mock.calls.map(([req]) => req.clientMessageId)).size).toBe(1);
  });

  it("an agent that is busy reads it at its next step: the voice says so, and no run is started", async () => {
    s.setBusy();
    expect(said(await handOff().spawn(WORK)).note).toContain("busy with earlier work and reads this at its next step");
    expect(s.messages.size).toBe(1);
    expect(s.runs).toBe(0);
  });

  it("an agent waiting for an answer or approval reads it after that, which the person is told", async () => {
    s.setBusy();
    s.getChat.mockResolvedValueOnce({ chat: { activity: ChatActivity.AWAITING_INPUT } });
    expect(said(await handOff().spawn(WORK)).note).toContain("waiting for the user's answer or approval");
    s.getChat.mockRejectedValueOnce(new Error("down"));
    expect(said(await handOff().spawn(WORK)).note).toContain("next step"); // not known: the plain words
  });

  it("not confirmed in time, it is on its way, not sent again, and its failure is told later", async () => {
    let fail!: (e: Error) => void;
    s.sendMessage.mockImplementationOnce(() => new Promise((_r, reject) => (fail = reject)));
    const h = handOff({ answerWithinMs: 5 });
    expect(said(await h.spawn(WORK))).toMatchObject({ ok: true, pending: true });
    expect(onUndelivered).not.toHaveBeenCalled();
    fail(new ConnectError("no such chat", Code.NotFound));
    await vi.waitFor(() => expect(onUndelivered).toHaveBeenCalledWith("From a voice call: Fix the flaky billing test."));
    expect(s.sendMessage).toHaveBeenCalledTimes(1);
  });

  it("a review or an investigation says so, and a request with no words is refused", async () => {
    expect(handOffMessage({ preset: "code_reviewer", prompt: "Review my branch" })).toBe("From a voice call: Review my branch\n\nThis is a review: report what you find; change nothing.");
    expect(handOffMessage({ preset: "researcher", prompt: "Why is p99 up?" })).toContain("change nothing");
    expect((await handOff().spawn({ preset: "general", prompt: " " })).isError).toBe(true);
    expect(s.sendMessage).not.toHaveBeenCalled();
  });
});
