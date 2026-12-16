// Copyright (c) 2026 Reliant Labs

/**
 * The Deepgram Voice Agent message flow against a fake WebSocket: no network,
 * no Web Audio. Each test plays the server's side of the protocol as
 * developers.deepgram.com documents it.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AudioIO, MicFrame } from "../audio";
import { DEEPGRAM_AGENT_URL, type TokenGrant } from "../deepgramAgent";
import { VoiceSession, summarizeLatency, type SocketLike, type ToolRunner } from "../voiceSession";

class FakeSocket implements SocketLike {
  binaryType = "blob";
  readyState = 1;
  sent: Array<string | ArrayBuffer> = [];
  onopen: SocketLike["onopen"] = null;
  onmessage: SocketLike["onmessage"] = null;
  onclose: SocketLike["onclose"] = null;
  onerror: SocketLike["onerror"] = null;
  url: string;
  protocols: string[];
  constructor(url: string, protocols: string[]) {
    this.url = url;
    this.protocols = protocols;
  }
  send(data: string | ArrayBuffer) {
    this.sent.push(data);
  }
  close() {
    this.readyState = 3;
  }
  /** The server sends a JSON message. */
  server(msg: Record<string, unknown>) {
    this.onmessage?.({ data: JSON.stringify(msg) });
  }
  /** The server sends agent audio. */
  audio(bytes: number) {
    this.onmessage?.({ data: new ArrayBuffer(bytes) });
  }
  json(): Array<Record<string, unknown>> {
    return this.sent.filter((d): d is string => typeof d === "string").map((d) => JSON.parse(d) as Record<string, unknown>);
  }
}

class FakeAudio implements AudioIO {
  clock: { now: number };
  onFrame: ((f: MicFrame) => void) | null = null;
  queuedUntil = 0;
  interrupts = 0;
  constructor(clock: { now: number }) {
    this.clock = clock;
  }
  async startCapture(onFrame: (f: MicFrame) => void) {
    this.onFrame = onFrame;
  }
  stopCapture() {
    this.onFrame = null;
  }
  /** 48 bytes = 1 ms at 24 kHz linear16. Starts 20 ms after arrival (jitter buffer). */
  chunkMs(pcm: ArrayBuffer) {
    return pcm.byteLength / 48;
  }
  play(pcm: ArrayBuffer) {
    const start = Math.max(this.clock.now + 20, this.queuedUntil);
    this.queuedUntil = start + this.chunkMs(pcm);
    return start;
  }
  playingUntil() {
    return this.queuedUntil;
  }
  interrupt() {
    this.interrupts++;
    this.queuedUntil = this.clock.now;
  }
  close() {}
  mic(at: number, rms: number) {
    this.onFrame?.({ pcm: new ArrayBuffer(2048), rms, at });
  }
}

const grant: TokenGrant = {
  access_token: "jwt-1",
  expires_in: 60,
  think: { provider: "anthropic", model: "claude-haiku-4-5" },
  speak_model: "aura-2-thalia-en",
};

async function flush() {
  for (let i = 0; i < 5; i++) await Promise.resolve();
}

function setup(opts: { partials?: boolean; run?: ToolRunner["run"] } = {}) {
  const clock = { now: 0 };
  const sockets: FakeSocket[] = [];
  const audio = new FakeAudio(clock);
  const run = vi.fn(opts.run ?? (async () => '{"ok":true}'));
  const session = new VoiceSession({
    fetchToken: async () => grant,
    createSocket: (url, protocols) => {
      const s = new FakeSocket(url, protocols);
      sockets.push(s);
      return s;
    },
    audio,
    tools: { definitions: [{ name: "list_recent_chats", description: "d", parameters: { type: "object" } }], run },
    prompt: "be brief",
    partials: opts.partials ?? false,
    now: () => clock.now,
  });
  return { clock, sockets, audio, run, session };
}

async function connect(t: ReturnType<typeof setup>) {
  await t.session.start();
  const agent = t.sockets[0];
  agent.server({ type: "Welcome", request_id: "r1" });
  agent.server({ type: "SettingsApplied" });
  await flush();
  return agent;
}

describe("VoiceSession", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("authenticates with the bearer subprotocol, sends Settings after Welcome, streams the mic after SettingsApplied", async () => {
    const t = setup();
    await t.session.start();
    const agent = t.sockets[0];
    expect(agent.url).toBe(DEEPGRAM_AGENT_URL);
    expect(agent.protocols).toEqual(["bearer", "jwt-1"]);
    expect(agent.sent).toHaveLength(0);

    agent.server({ type: "Welcome" });
    const settings = agent.json()[0] as { type: string; agent: Record<string, any> };
    expect(settings.type).toBe("Settings");
    expect(settings.agent.listen.provider).toMatchObject({ model: "flux-general-en", version: "v2" });
    expect(settings.agent.think.provider).toEqual({ type: "anthropic", model: "claude-haiku-4-5" });
    expect(settings.agent.think.endpoint).toBeUndefined();
    expect(settings.agent.think.functions[0].name).toBe("list_recent_chats");
    expect(settings.agent.speak.provider).toEqual({ type: "deepgram", model: "aura-2-thalia-en" });

    t.audio.mic(10, 0.5);
    expect(agent.sent.filter((d) => d instanceof ArrayBuffer)).toHaveLength(0); // not before SettingsApplied
    agent.server({ type: "SettingsApplied" });
    await flush();
    expect(t.session.getState().status).toBe("live");
    t.audio.mic(20, 0.5);
    expect(agent.sent.filter((d) => d instanceof ArrayBuffer)).toHaveLength(1);
  });

  it("passes a custom think endpoint (e.g. LiteLLM) through to Settings", async () => {
    const t = setup();
    const custom: TokenGrant = { ...grant, think: { provider: "open_ai", model: "front", url: "https://x.example/v1/chat/completions", headers: { authorization: "Bearer k" } } };
    const session = new VoiceSession({
      fetchToken: async () => custom,
      createSocket: (url, protocols) => {
        const s = new FakeSocket(url, protocols);
        t.sockets.push(s);
        return s;
      },
      audio: t.audio,
      tools: { definitions: [], run: t.run },
      prompt: "p",
      partials: false,
    });
    await session.start();
    t.sockets[0].server({ type: "Welcome" });
    const think = (t.sockets[0].json()[0] as { agent: { think: Record<string, unknown> } }).agent.think;
    expect(think.provider).toEqual({ type: "open_ai", model: "front" });
    expect(think.endpoint).toEqual({ url: "https://x.example/v1/chat/completions", headers: { authorization: "Bearer k" } });
  });

  it("measures end of speech → first agent audio, beside Deepgram's LatencyReport", async () => {
    const t = setup();
    const agent = await connect(t);
    // The user speaks until t=1000, then silence.
    for (const at of [800, 900, 1000]) t.audio.mic(at, 0.3);
    for (const at of [1064, 1128, 1192]) t.audio.mic(at, 0.001);
    agent.server({ type: "UserStartedSpeaking" });
    agent.server({ type: "ConversationText", role: "user", content: "What's running?" });
    agent.server({ type: "LatencyReport", ttt_token_latency: 0.3 });
    agent.server({ type: "LatencyReport", ttt_text_latency: 0.3 });
    agent.server({ type: "LatencyReport", tts_latency: 0.1 });
    agent.server({ type: "LatencyReport", total_latency: 0.55 });
    agent.server({ type: "ConversationText", role: "assistant", content: "Two chats are working." });
    t.clock.now = 1600;
    agent.audio(48 * 500); // 500 ms of audio, sounding from 1620
    agent.server({ type: "AgentAudioDone" });

    const [turn] = t.session.getState().turns;
    expect(turn).toMatchObject({ kind: "reply", userText: "What's running?", speechEndAt: 1000, firstAudioAt: 1620, clientMs: 620 });
    expect(turn.deepgram).toEqual({ ttt_token_latency: 0.3, ttt_text_latency: 0.3, tts_latency: 0.1, total_latency: 0.55 });
    expect(summarizeLatency(t.session.getState().turns)).toMatchObject({ count: 1, avgMs: 620, avgDeepgramMs: 550 });
  });

  it("does not count the greeting or narration as replies", async () => {
    const t = setup();
    const agent = await connect(t);
    t.clock.now = 100;
    agent.audio(4800);
    agent.server({ type: "AgentAudioDone" });
    expect(t.session.getState().turns[0]).toMatchObject({ kind: "greeting", clientMs: null });
    expect(summarizeLatency(t.session.getState().turns).count).toBe(0);
  });

  it("barge-in: drops playback and marks the reply cut with the share that was heard", async () => {
    const t = setup();
    const agent = await connect(t);
    t.audio.mic(500, 0.3);
    agent.server({ type: "UserStartedSpeaking" });
    agent.server({ type: "ConversationText", role: "user", content: "Tell me everything" });
    agent.server({ type: "ConversationText", role: "assistant", content: "0123456789".repeat(10) });
    t.clock.now = 1000;
    agent.audio(48 * 2000); // 2 s of audio from 1020 to 3020
    t.clock.now = 1520; // a quarter heard
    const before = t.audio.interrupts;
    agent.server({ type: "UserStartedSpeaking" });

    expect(t.audio.interrupts).toBe(before + 1);
    expect(t.audio.playingUntil()).toBe(1520);
    const st = t.session.getState();
    const reply = st.transcript.find((e) => e.role === "agent");
    expect(reply).toMatchObject({ cut: true, heardChars: 25 });
    expect(st.turns[0].cut).toBe(true);

    // The next agent audio is a new turn, a reply to the interruption.
    agent.server({ type: "ConversationText", role: "user", content: "Stop, just the summary" });
    t.clock.now = 2200;
    agent.audio(4800);
    expect(t.session.getState().turns[1]).toMatchObject({ kind: "reply", userText: "Stop, just the summary" });
  });

  it("runs a client-side function call and answers with FunctionCallResponse", async () => {
    const t = setup({ run: async () => '{"chats":[]}' });
    const agent = await connect(t);
    agent.server({
      type: "FunctionCallRequest",
      functions: [{ id: "fc_1", name: "list_recent_chats", arguments: '{"limit":3}', client_side: true }],
    });
    await flush();
    expect(t.run).toHaveBeenCalledWith("list_recent_chats", '{"limit":3}');
    expect(agent.json().at(-1)).toEqual({ type: "FunctionCallResponse", id: "fc_1", name: "list_recent_chats", content: '{"chats":[]}' });
    expect(t.session.getState().tools[0]).toMatchObject({ id: "fc_1", status: "ok" });
  });

  it("never answers a call Deepgram cancelled, and ignores server-side calls", async () => {
    let release: (v: string) => void = () => undefined;
    const t = setup({ run: () => new Promise<string>((r) => (release = r)) });
    const agent = await connect(t);
    agent.server({
      type: "FunctionCallRequest",
      functions: [
        { id: "fc_2", name: "list_recent_chats", arguments: "{}", client_side: true },
        { id: "fc_3", name: "end_call", arguments: "{}", client_side: false },
      ],
    });
    agent.server({ type: "FunctionCallCancelled", functions: [{ id: "fc_2", name: "list_recent_chats" }] });
    release('{"late":true}');
    await flush();
    expect(t.run).toHaveBeenCalledTimes(1);
    expect(agent.json().filter((m) => m.type === "FunctionCallResponse")).toHaveLength(0);
    expect(t.session.getState().tools[0].status).toBe("cancelled");
  });

  it("narrates with InjectAgentMessage(queue), retrying while the server refuses", async () => {
    const t = setup();
    const agent = await connect(t);
    t.session.narrate('The chat "Add dark mode" just finished.');
    const injects = () => agent.json().filter((m) => m.type === "InjectAgentMessage");
    expect(injects()).toEqual([{ type: "InjectAgentMessage", message: 'The chat "Add dark mode" just finished.', behavior: "queue" }]);

    agent.server({ type: "InjectionRefused" }); // the user is mid-turn
    vi.advanceTimersByTime(1600);
    expect(injects()).toHaveLength(2);

    agent.server({ type: "ConversationText", role: "assistant", content: 'The chat "Add dark mode" just finished.' });
    t.clock.now = 5000;
    agent.audio(4800);
    const st = t.session.getState();
    expect(st.narrationQueue).toEqual([]);
    expect(st.transcript.at(-1)).toMatchObject({ role: "agent", narration: true });
    expect(st.turns.at(-1)?.kind).toBe("narration");
  });

  it("shows live partials from the Flux sidecar, fed the same mic audio", async () => {
    const t = setup({ partials: true });
    const agent = await connect(t);
    const sidecar = t.sockets[1];
    expect(sidecar.url).toMatch(/^wss:\/\/api\.deepgram\.com\/v2\/listen\?model=flux-general-en/);
    expect(sidecar.protocols).toEqual(["bearer", "jwt-1"]);
    t.audio.mic(10, 0.2);
    expect(sidecar.sent.filter((d) => d instanceof ArrayBuffer)).toHaveLength(1);
    expect(agent.sent.filter((d) => d instanceof ArrayBuffer)).toHaveLength(1);

    sidecar.server({ type: "TurnInfo", event: "Update", turn_index: 0, transcript: "start a chat to" });
    expect(t.session.getState().partial).toBe("start a chat to");
    sidecar.server({ type: "TurnInfo", event: "EndOfTurn", turn_index: 0, transcript: "start a chat to fix it" });
    expect(t.session.getState().partial).toBe("");
  });

  it("surfaces a Deepgram Error and a token failure as an error state", async () => {
    const t = setup();
    const agent = await connect(t);
    agent.server({ type: "Error", code: "INVALID_SETTINGS", description: "bad model" });
    expect(t.session.getState()).toMatchObject({ status: "error", error: "Deepgram error INVALID_SETTINGS: bad model" });

    const bad = new VoiceSession({
      fetchToken: async () => {
        throw new Error("401 unauthorized");
      },
      createSocket: () => {
        throw new Error("must not open");
      },
      audio: t.audio,
      tools: { definitions: [], run: t.run },
      prompt: "p",
    });
    await bad.start();
    expect(bad.getState()).toMatchObject({ status: "error", error: "Could not get a Deepgram token: 401 unauthorized" });
  });
});
