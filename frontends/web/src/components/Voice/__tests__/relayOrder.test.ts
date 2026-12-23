// Copyright (c) 2026 Reliant Labs

/**
 * From starting a voice chat to the result of its first calls, in every order
 * the server can put them: a request is refused until the agent's loop
 * listens; while the agent is mid-turn it waits, and is saved after that
 * turn's reply under an id of the server's own; several that waited are read
 * together. The voice must be given each request's own result, and never be
 * told that work Reliant has was not done: it would start it twice.
 */

import { create } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";
import { ChatSchema, ContentBlockType, DisplayStyle, MessageRole, MessageSchema, StreamingState, WorkflowState, type Message } from "../../../gen/reliant/v1/chat_pb";
import { relayAnswer, relayMessage, requestOf } from "../relayAnswer";
import { VOICE_CHAT_BOOTSTRAP, createVoiceChat, type VoiceChatClients } from "../voiceChat";

const CHAT = "c1";

/** A chat run by a clock: each step of the agent's happens at its time. */
function server(opts: { listensAt?: number } = {}) {
  let clock = 0;
  let seq = 0n;
  const rows: Message[] = [];
  const accepted: string[] = [];
  const queue: string[] = [];
  let steps: Array<{ at: number; run: () => void }> = [];
  const add = (role: MessageRole, blocks: Array<Record<string, unknown>>, extra = {}) =>
    void rows.push(create(MessageSchema, { id: `srv-${++seq}`, seq, chatId: CHAT, thread: CHAT, role, streamingState: StreamingState.COMPLETE, contentBlocks: blocks as never, ...extra }));
  const say = (text: string, extra = {}) => add(MessageRole.ASSISTANT, [{ type: ContentBlockType.TEXT, content: text }], extra);
  const call = (tool: string, args: object, id: string) => add(MessageRole.ASSISTANT, [{ type: ContentBlockType.TOOL_CALL, toolName: tool, toolCallId: id, input: JSON.stringify(args) }]);
  const result = (id: string, content: string, isError = false) => add(MessageRole.TOOL, [{ type: ContentBlockType.TOOL_RESULT, toolCallId: id, content, isError }]);
  /** The next turn begins: everything waiting is saved, in the order it came. */
  const drain = () => {
    if (queue.length > 0) add(MessageRole.USER, [{ type: ContentBlockType.TEXT, content: "<system>delivery</system>" }], { displayStyle: DisplayStyle.HIDDEN });
    for (const text of queue.splice(0)) add(MessageRole.USER, [{ type: ContentBlockType.TEXT, content: text }]);
  };
  const at = (ms: number, run: () => void) => (steps = [...steps, { at: ms, run }].sort((a, b) => a.at - b.at));
  const tick = (ms: number) => {
    clock += ms;
    while (steps.length > 0 && steps[0].at <= clock) steps.shift()!.run();
  };
  const sendMessage = vi.fn(async (req: { messages: Array<{ content: string }>; clientMessageId: string }) => {
    if (clock < (opts.listensAt ?? 0)) throw new ConnectError("not delivered", Code.FailedPrecondition, { "x-forge-error-reason": "run_no_listening_agent" });
    if (!accepted.includes(req.clientMessageId)) {
      accepted.push(req.clientMessageId);
      queue.push(req.messages[0].content);
    }
    return { queued: true };
  });
  const clients = {
    chat: {
      startChat: async () => {
        add(MessageRole.USER, [{ type: ContentBlockType.TEXT, content: VOICE_CHAT_BOOTSTRAP }]);
        return { chat: create(ChatSchema, { id: CHAT }) };
      },
      sendMessage,
      listMessages: vi.fn(async () => ({ messages: [...rows] })),
      getChat: async () => ({ chat: create(ChatSchema, { id: CHAT, workflowState: WorkflowState.ACTIVE }) }),
      getToolResult: vi.fn(),
    },
    questions: { listPendingQuestions: async () => ({ questions: [] }) },
    approvals: { listApprovalsByChat: async () => ({ approvals: [] }) },
  } as unknown as VoiceChatClients;
  const news: string[] = [];
  let ids = 0;
  const vc = createVoiceChat(clients, {
    thinkTag: "fast",
    onNews: (t) => news.push(t),
    newId: () => `ref-${++ids}`,
    now: () => clock,
    // Two requests that wait at once share the clock: each lets the other run.
    sleep: async (ms) => {
      await Promise.resolve();
      tick(ms);
    },
  });
  return { vc, clients, rows, accepted, sendMessage, news, say, call, result, drain, at, tick };
}
const poem = { preset: "general", prompt: "Write a poem", title: "Poem" };
const spawned = (id: string) => `Spawned "x" as agent_id: ${id} (status: running)`;
const read = (s: string) => JSON.parse(s) as { ok?: boolean; pending?: boolean; result?: string; error?: string };

describe("a request and the setup turn", () => {
  it("sent before the agent's loop registers, saved after the setup reply: the spawn's own result, from one request", async () => {
    const s = server({ listensAt: 900 });
    await s.vc.start("p1");
    s.at(2_800, () => s.say("Ready."));
    s.at(3_100, s.drain);
    s.at(5_900, () => s.call("spawn", poem, "t1"));
    s.at(6_100, () => s.result("t1", spawned("agent-1")));
    expect(read(await s.vc.relay("spawn", poem)).result).toContain("agent-1");
    expect(s.accepted).toHaveLength(1);
    expect(s.sendMessage.mock.calls.length).toBeGreaterThan(1);
  });

  it("the setup reply is no answer, whether the request's row is there yet or not", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(100, () => s.say("Ready."));
    s.at(9_000, s.drain); // seen without its row for a long time
    s.at(12_000, () => s.call("spawn", poem, "t1"));
    s.at(12_100, () => s.result("t1", spawned("agent-1")));
    expect(read(await s.vc.relay("spawn", poem)).result).toContain("agent-1");
  });

  it("read in the setup turn itself", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(500, s.drain);
    s.at(1_000, () => s.call("spawn", poem, "t1"));
    s.at(1_100, () => s.result("t1", spawned("agent-1")));
    expect(read(await s.vc.relay("spawn", poem)).result).toContain("agent-1");
  });

  it("accepted and not answered in time is not confirmed, never failed; what became of it is not told as news when it worked", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(100, () => s.say("Ready."));
    const out = read(await s.vc.relay("spawn", poem));
    expect(out).toMatchObject({ ok: true, pending: true });
    expect(out.error).toBeUndefined();
    expect(JSON.parse(await s.vc.status())).toMatchObject({ delegated: true, requests_not_confirmed_yet: ["spawn Poem"] });
    s.drain();
    s.call("spawn", poem, "t1");
    s.result("t1", spawned("agent-1"));
    await s.vc.poll();
    expect(s.news).toEqual([]);
    expect(JSON.parse(await s.vc.status()).sub_agents).toEqual([{ agent_id: "agent-1", title: "Poem" }]);
  });

  it("not confirmed, and then not done: the person is told, once", async () => {
    const s = server();
    await s.vc.start("p1");
    expect(read(await s.vc.relay("spawn", poem)).pending).toBe(true);
    s.drain();
    s.say("I can't do that.");
    await s.vc.poll();
    await s.vc.poll();
    expect(s.news).toEqual([expect.stringMatching(/^A spawn request \(Poem\) did not go through.*I can't do that/)]);
  });

  it("each of two not confirmed is given up in its own time, with nothing more from the chat, and a look that fails is made again", async () => {
    vi.useFakeTimers();
    try {
      const s = server();
      const news: string[] = [];
      const vc = createVoiceChat(s.clients, { thinkTag: "fast", onNews: (t) => news.push(t) });
      await vc.start("p1");
      const ask = async (what: string) => {
        const answer = vc.relay("spawn", { ...poem, title: what });
        await vi.advanceTimersByTimeAsync(20_000);
        expect(read(await answer).pending).toBe(true);
      };
      await ask("First");
      await vi.advanceTimersByTimeAsync(2 * 60_000);
      await ask("Second");
      await vi.advanceTimersByTimeAsync(3 * 60_000);
      expect(news).toHaveLength(1);
      vi.mocked(s.clients.chat.listMessages).mockRejectedValueOnce(new ConnectError("network", Code.Unavailable));
      await vi.advanceTimersByTimeAsync(3 * 60_000);
      expect(news).toHaveLength(2);
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });

  it("not confirmed at all: after some minutes the person is told to look", async () => {
    const s = server();
    await s.vc.start("p1");
    await s.vc.relay("spawn", poem);
    s.tick(6 * 60_000);
    await s.vc.poll();
    await s.vc.poll();
    expect(s.news).toEqual([expect.stringContaining("never confirmed a spawn request")]);
  });
});

describe("requests that waited together", () => {
  const other = { preset: "general", prompt: "Fix the build", title: "Build" };

  it.each([
    ["in order", ["poem", "build"]],
    ["the other way round", ["build", "poem"]],
  ])("each gets its own result when the calls are made %s", async (_how, order) => {
    const s = server();
    await s.vc.start("p1");
    s.at(100, () => s.say("Ready."));
    s.at(1_500, s.drain);
    s.at(2_000, () => {
      for (const what of order) {
        s.call("spawn", what === "poem" ? poem : other, `t-${what}`);
        s.result(`t-${what}`, spawned(`agent-${what}`));
      }
      s.say("Both started.");
    });
    const [a, b] = await Promise.all([s.vc.relay("spawn", poem), s.vc.relay("spawn", other)]);
    expect(read(a).result).toContain("agent-poem");
    expect(read(b).result).toContain("agent-build");
  });

  it("the same thing asked for twice and made once: neither is told it failed, nor that it was done", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(1_500, s.drain);
    s.at(2_000, () => {
      s.call("spawn", poem, "t1");
      s.result("t1", spawned("agent-1"));
      s.say("Started it.");
    });
    const both = await Promise.all([s.vc.relay("spawn", poem), s.vc.relay("spawn", poem)]);
    for (const answer of both) expect(read(answer)).toMatchObject({ ok: true, pending: true });
  });

  it("the same thing asked for twice and made twice: each gets a result of its own", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(1_500, s.drain);
    s.at(2_000, () => {
      for (const n of [1, 2]) {
        s.call("spawn", poem, `t${n}`);
        s.result(`t${n}`, spawned(`agent-${n}`));
      }
      s.say("Started both.");
    });
    const both = await Promise.all([s.vc.relay("spawn", poem), s.vc.relay("spawn", poem)]);
    expect(both.map((a) => /agent-\d/.exec(read(a).result ?? "")?.[0]).sort()).toEqual(["agent-1", "agent-2"]);
  });

  it("one made and one not: the first is started, only the second failed", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(1_500, s.drain);
    s.at(2_000, () => {
      s.call("spawn", poem, "t1");
      s.result("t1", spawned("agent-1"));
      s.say("Started the poem.");
    });
    const [a, b] = await Promise.all([s.vc.relay("spawn", poem), s.vc.relay("spawn", other)]);
    expect(read(a).result).toContain("agent-1");
    expect(read(b).error).toContain("made no spawn call");
  });

  it("different tools: a check beside a spawn gets the check's answer", async () => {
    const s = server();
    await s.vc.start("p1");
    s.at(1_500, s.drain);
    s.at(2_000, () => {
      s.call("spawn", poem, "t1");
      s.result("t1", spawned("agent-1"));
      s.call("spawn_status", {}, "t2");
      s.result("t2", "One agent, working.");
    });
    const [a, b] = await Promise.all([s.vc.relay("spawn", poem), s.vc.relay("spawn_status", {})]);
    expect(read(a).result).toContain("agent-1");
    expect(read(b).result).toContain("One agent, working.");
  });
});

describe("a sub-agent's end", () => {
  const ended = (s: ReturnType<typeof server>) => s.rows.push(create(MessageSchema, { seq: 900n, chatId: CHAT, thread: CHAT, role: MessageRole.SYSTEM, displayStyle: DisplayStyle.INFO, contentBlocks: [{ type: ContentBlockType.TEXT, content: 'spawn "Poem" completed' }] }));

  it("read together with a new request: the words beside that request's call are not its report, and the reply after both is not called one", async () => {
    const s = server();
    await s.vc.start("p1");
    ended(s);
    s.rows.push(create(MessageSchema, { seq: 901n, chatId: CHAT, thread: CHAT, role: MessageRole.USER, contentBlocks: [{ type: ContentBlockType.TEXT, content: relayMessage("spawn", poem, "r9") }] }));
    s.rows.push(create(MessageSchema, { seq: 902n, chatId: CHAT, thread: CHAT, role: MessageRole.ASSISTANT, streamingState: StreamingState.COMPLETE, contentBlocks: [{ type: ContentBlockType.TEXT, content: "Starting that." }, { type: ContentBlockType.TOOL_CALL, toolName: "spawn", toolCallId: "t9", input: "{}" }] }));
    await s.vc.poll();
    expect(s.news).toEqual([]);
    s.rows.push(create(MessageSchema, { seq: 903n, chatId: CHAT, thread: CHAT, role: MessageRole.ASSISTANT, streamingState: StreamingState.COMPLETE, contentBlocks: [{ type: ContentBlockType.TEXT, content: "Started another." }] }));
    await s.vc.poll();
    expect(s.news).toEqual([expect.stringMatching(/^Poem finished\. What the chat said next .*Started another/)]);
  });
});

describe("spawn_send, spawn_status and spawn_stop", () => {
  it.each([
    ["spawn_send", { agent_id: "agent-1", message: "use British spelling" }],
    ["spawn_status", { agent_id: "agent-1" }],
    ["spawn_stop", { agent_id: "agent-1" }],
  ] as const)("%s waits past the reply of a turn that never saw it", async (tool, args) => {
    const s = server();
    await s.vc.start("p1");
    s.at(100, () => s.say("The poem is done: waves fold."));
    s.at(1_000, s.drain);
    s.at(2_000, () => s.call(tool, { ...args, subject: "added by the agent" }, "t1"));
    s.at(2_100, () => s.result("t1", `${tool} done`));
    expect(read(await s.vc.relay(tool, args)).result).toContain(`${tool} done`);
  });
});

describe("delivery", () => {
  it("while the chat is still being created: not confirmed, and sent when there is one", async () => {
    const s = server();
    let created!: () => void;
    const real = s.clients.chat.startChat;
    s.clients.chat.startChat = ((req: never) => new Promise((r) => (created = () => r(real(req) as never)))) as never;
    void s.vc.start("p1");
    expect(read(await s.vc.relay("spawn", poem)).pending).toBe(true);
    expect(s.accepted).toEqual([]);
    created();
    await vi.waitFor(() => expect(s.accepted).toHaveLength(1));
  });

  it("a chat that could not be created is a failure: nothing has the request", async () => {
    const s = server();
    s.clients.chat.startChat = (async () => Promise.reject(new ConnectError("no machine", Code.Unavailable))) as never;
    s.vc.start("p1").catch(() => undefined);
    expect(read(await s.vc.relay("spawn", poem)).error).toBe("no machine");
  });

  it("a machine that is still waking: not confirmed, and the same request goes in once it is up", async () => {
    vi.useFakeTimers();
    try {
      const s = server();
      await s.vc.start("p1");
      s.sendMessage.mockRejectedValueOnce(new ConnectError("the machine is starting", Code.Unavailable, { "x-forge-error-reason": "daemon_starting" }));
      expect(read(await s.vc.relay("spawn", poem))).toMatchObject({ ok: true, pending: true });
      expect(s.accepted).toEqual([]);
      await vi.advanceTimersByTimeAsync(30_000);
      expect(s.accepted).toHaveLength(1);
      expect(new Set(s.sendMessage.mock.calls.map(([req]) => req.clientMessageId)).size).toBe(1);
      s.vc.close();
    } finally {
      vi.useRealTimers();
    }
  });

  it("an answer that keeps getting lost is not confirmed: Reliant may have it", async () => {
    const s = server();
    await s.vc.start("p1");
    s.sendMessage.mockRejectedValue(new ConnectError("gone", Code.Unavailable));
    expect(read(await s.vc.relay("spawn", poem))).toMatchObject({ ok: true, pending: true });
  });

  it("a read that fails says nothing about the request", async () => {
    const s = server();
    await s.vc.start("p1");
    vi.mocked(s.clients.chat.listMessages).mockRejectedValueOnce(new ConnectError("gone", Code.Unavailable));
    s.at(500, s.drain);
    s.at(1_000, () => {
      s.call("spawn", poem, "t1");
      s.result("t1", spawned("agent-1"));
    });
    expect(read(await s.vc.relay("spawn", poem)).result).toContain("agent-1");
  });
});

describe("relayAnswer", () => {
  const row = (role: MessageRole, blocks: Array<Record<string, unknown>>, extra = {}) => create(MessageSchema, { role, streamingState: StreamingState.COMPLETE, contentBlocks: blocks as never, ...extra });
  const text = (content: string) => [{ type: ContentBlockType.TEXT, content }];
  const ask = (args: object, ref: string) => row(MessageRole.USER, text(relayMessage("spawn", args as Record<string, unknown>, ref)));
  const made = (args: object, id: string) => [
    row(MessageRole.ASSISTANT, [{ type: ContentBlockType.TOOL_CALL, toolName: "spawn", toolCallId: id, input: JSON.stringify(args) }]),
    row(MessageRole.TOOL, [{ type: ContentBlockType.TOOL_RESULT, toolCallId: id, content: id }]),
  ];

  it("a request's text gives it back, whatever its words", () => {
    const args = { prompt: 'Say "hi" [ref not-this]\nthen stop' };
    expect(requestOf(relayMessage("spawn", args, "r-1"))).toEqual({ tool: "spawn", args, ref: "r-1" });
    expect(requestOf("Hello")).toBeNull();
  });

  it("a call the agent worded its own way is the one request's; of two it cannot be told whose, nobody's", () => {
    expect(relayAnswer([ask({ prompt: "a" }, "r1"), ...made({ prompt: "A." }, "t1")], "r1")).toMatchObject({ kind: "result", toolCallId: "t1" });
    const both = [ask({ prompt: "a" }, "r1"), ask({ prompt: "b" }, "r2"), ...made({ prompt: "C" }, "t1"), row(MessageRole.ASSISTANT, text("Done."))];
    expect(relayAnswer(both, "r1")).toBeNull();
    expect(relayAnswer(both, "r2")).toBeNull();
    // Once the other one's call is known, what is left is told.
    const known = [ask({ prompt: "a" }, "r1"), ask({ prompt: "b" }, "r2"), ...made({ prompt: "A!" }, "t1"), ...made({ prompt: "b" }, "t2"), row(MessageRole.ASSISTANT, text("Done."))];
    expect(relayAnswer(known, "r1")).toMatchObject({ toolCallId: "t1" });
    expect(relayAnswer(known, "r2")).toMatchObject({ toolCallId: "t2" });
  });

  it("a warning, a spoken line or a reply still being written does not end the turn", () => {
    for (const extra of [{ displayStyle: DisplayStyle.WARNING }, { displayStyle: DisplayStyle.TRANSCRIPT }, { streamingState: StreamingState.STREAMING }]) {
      expect(relayAnswer([ask({ prompt: "a" }, "r1"), row(MessageRole.ASSISTANT, text("Waiting for the limit to reset"), extra)], "r1")).toBeNull();
    }
  });

  it("an earlier request's call is not a later one's", () => {
    const rows = [ask({ prompt: "a" }, "r1"), ...made({ prompt: "a" }, "t1"), row(MessageRole.ASSISTANT, text("Started.")), ask({ prompt: "a" }, "r2")];
    expect(relayAnswer(rows, "r2")).toBeNull();
    expect(relayAnswer([...rows, ...made({ prompt: "a" }, "t2")], "r2")).toMatchObject({ toolCallId: "t2" });
  });
});
