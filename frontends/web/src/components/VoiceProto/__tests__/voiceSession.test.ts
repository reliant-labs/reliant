// Copyright (c) 2026 Reliant Labs

/**
 * The browser side of control-plane's voice session (/v1/voice/session)
 * against a fake WebSocket: no network, no Web Audio. Each test plays the
 * server's side of the protocol (control-plane internal/voicesession).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AudioIO, MicFrame } from "../audio";
import { bearerProtocols, buildSettings, DEFAULT_TUNING, voiceSessionUrl } from "../voiceProtocol";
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
  /** The server sends a JSON event. */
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
  pcmFrames(): number {
    return this.sent.filter((d) => d instanceof ArrayBuffer).length;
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
  mic(at: number) {
    this.onFrame?.({ pcm: new ArrayBuffer(640), rms: 0.3, at });
  }
}

const URL_ = "wss://api.example.com/v1/voice/session";

async function flush() {
  for (let i = 0; i < 5; i++) await Promise.resolve();
}

function setup(opts: { run?: ToolRunner["run"]; protocols?: () => Promise<string[]> } = {}) {
  const clock = { now: 0 };
  const sockets: FakeSocket[] = [];
  const audio = new FakeAudio(clock);
  const run = vi.fn(opts.run ?? (async () => '{"ok":true}'));
  const session = new VoiceSession({
    url: URL_,
    protocols: opts.protocols ?? (async () => bearerProtocols("session-jwt")),
    createSocket: (url, protocols) => {
      const s = new FakeSocket(url, protocols);
      sockets.push(s);
      return s;
    },
    audio,
    tools: { definitions: [{ name: "list_recent_chats", description: "d", parameters: { type: "object" } }], run },
    prompt: "be brief",
    greeting: "Hi.",
    now: () => clock.now,
  });
  return { clock, sockets, audio, run, session };
}

async function connect(t: ReturnType<typeof setup>) {
  await t.session.start();
  const ws = t.sockets[0];
  ws.server({ type: "session", session_id: "s1", think_model: "claude-haiku-4-5", think_tag: "fast", stt_model: "nova-3", tts_model: "aura-2-thalia-en" });
  ws.server({ type: "ready" });
  await flush();
  return ws;
}

describe("voiceProtocol", () => {
  it("builds the session URL on the API origin", () => {
    expect(voiceSessionUrl("https://api.example.com")).toBe("wss://api.example.com/v1/voice/session");
    expect(voiceSessionUrl("http://localhost:5173/")).toBe("ws://localhost:5173/v1/voice/session");
    expect(voiceSessionUrl("/_api/@cp", "https://app.example.com/voice")).toBe("wss://app.example.com/_api/@cp/v1/voice/session");
  });

  it("carries the session token as subprotocols, nothing for a cookie session", () => {
    expect(bearerProtocols("t")).toEqual(["bearer", "t"]);
    expect(bearerProtocols(null)).toEqual([]);
  });

  it("never lets the eager threshold exceed the end-of-turn threshold", () => {
    const s = buildSettings({ prompt: "p", functions: [], tuning: { ...DEFAULT_TUNING, eotThreshold: 0.6, eagerEotThreshold: 0.9 } });
    expect(s).toMatchObject({ type: "settings", eot_threshold: 0.6, eager_eot_threshold: 0.6 });
  });
});

describe("VoiceSession", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("authenticates with the bearer subprotocol, sends settings on session, streams the mic once ready", async () => {
    const t = setup();
    await t.session.start();
    const ws = t.sockets[0];
    expect(ws.url).toBe(URL_);
    expect(ws.protocols).toEqual(["bearer", "session-jwt"]);
    expect(ws.sent).toHaveLength(0);

    ws.server({ type: "session", session_id: "s1", think_model: "claude-haiku-4-5", think_tag: "fast", stt_model: "nova-3", tts_model: "aura-2-thalia-en" });
    const [settings] = ws.json();
    expect(settings).toMatchObject({ type: "settings", prompt: "be brief", greeting: "Hi." });
    expect((settings.tools as Array<{ name: string }>)[0].name).toBe("list_recent_chats");
    expect(t.session.getState().model).toContain("claude-haiku-4-5");

    t.audio.mic(10);
    expect(ws.pcmFrames()).toBe(0); // no capture before ready
    ws.server({ type: "ready" });
    await flush();
    expect(t.session.getState().status).toBe("live");
    t.audio.mic(20);
    expect(ws.pcmFrames()).toBe(1);
  });

  it("holds no key: the only credential is the browser's own session token, and nothing it sends names a key", async () => {
    const fetchSpy = vi.spyOn(globalThis, "fetch");
    const t = setup();
    const ws = await connect(t);
    expect(fetchSpy).not.toHaveBeenCalled(); // no token route, no Deepgram, no LiteLLM
    const wire = JSON.stringify(ws.json());
    expect(wire).not.toMatch(/key|token|authorization|deepgram|litellm/i);
    expect(ws.url).not.toMatch(/deepgram|litellm|[?&](key|token)=/i);
    fetchSpy.mockRestore();
  });

  it("measures the server's end of turn → audio sent, and end of turn → audio played here", async () => {
    const t = setup();
    const ws = await connect(t);
    t.clock.now = 1000;
    ws.server({ type: "eager", turn_id: 2, text: "What's running" });
    expect(t.session.getState().agentThinking).toBe(true);
    ws.server({ type: "user_turn", turn_id: 2, text: "What's running?", eager: true });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Two chats are working." });
    ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
    t.clock.now = 1400;
    ws.audio(48 * 500); // 500 ms, sounding from 1420
    ws.server({ type: "latency", turn_id: 2, kind: "reply", eot_to_first_audio_sent_ms: 380, eot_to_llm_first_token_ms: 120, llm_streamed: true, tts_first_audio_before_llm_end: true });
    ws.server({ type: "agent_done", turn_id: 2 });

    const turn = t.session.getState().turns.find((x) => x.id === 2);
    expect(turn).toMatchObject({ kind: "reply", userText: "What's running?", eager: true, playedFirstAudioMs: 420, serverFirstAudioMs: 380 });
    expect(turn?.server).toMatchObject({ llm_streamed: true, tts_first_audio_before_llm_end: true });
    expect(summarizeLatency(t.session.getState().turns)).toMatchObject({ count: 1, avgMs: 420, avgServerMs: 380 });
  });

  it("a resumed turn stops the thinking indicator", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "eager", turn_id: 3, text: "so" });
    ws.server({ type: "resumed", turn_id: 3 });
    expect(t.session.getState().agentThinking).toBe(false);
  });

  it("barge-in: drops playback at once and reports how much played; turn_cut records what was heard", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "user_turn", turn_id: 2, text: "Tell me everything", eager: false });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "First thing. Second thing." });
    ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
    t.clock.now = 100;
    ws.audio(48 * 1000); // sounds 120 → 1120
    t.clock.now = 420; // 300 ms played
    ws.server({ type: "barge_in", turn_id: 2 });
    expect(t.audio.interrupts).toBe(1);
    expect(ws.json().at(-1)).toEqual({ type: "played", turn_id: 2, ms: 300 });
    ws.audio(48 * 200); // late audio of the cut turn is dropped
    expect(t.audio.queuedUntil).toBe(420);

    ws.server({ type: "turn_cut", turn_id: 2, heard: "First thing.", generated: "First thing. Second thing.", played_ms: 300 });
    const entry = t.session.getState().transcript.find((e) => e.role === "agent");
    expect(entry).toMatchObject({ cut: true, heardChars: "First thing.".length });
    expect(t.session.getState().turns.find((x) => x.id === 2)?.cut).toBe(true);
  });

  it("runs a tool call in the browser and returns its result", async () => {
    const t = setup({ run: async () => '{"chats":[]}' });
    const ws = await connect(t);
    ws.server({ type: "tool_call", turn_id: 2, id: "call_1", name: "list_recent_chats", arguments: "{}" });
    await flush();
    expect(t.run).toHaveBeenCalledWith("list_recent_chats", "{}");
    expect(ws.json().at(-1)).toEqual({ type: "tool_result", id: "call_1", content: '{"chats":[]}' });
    expect(t.session.getState().tools[0]).toMatchObject({ name: "list_recent_chats", status: "ok" });
  });

  it("narrate asks the server to speak; the narration leaves the queue when it is spoken", async () => {
    const t = setup();
    const ws = await connect(t);
    t.session.narrate("The deploy chat finished.");
    expect(ws.json().at(-1)).toEqual({ type: "narrate", text: "The deploy chat finished." });
    expect(t.session.getState().narrationQueue).toHaveLength(1);
    ws.server({ type: "agent_text", turn_id: 5, kind: "narration", text: "The deploy chat finished." });
    expect(t.session.getState().narrationQueue).toHaveLength(0);
    expect(t.session.getState().transcript.at(-1)).toMatchObject({ role: "agent", narration: true });
    // A narration is not a reply: it never counts toward reply latency.
    ws.server({ type: "audio_start", turn_id: 5, kind: "narration" });
    ws.audio(4800);
    expect(summarizeLatency(t.session.getState().turns).count).toBe(0);
  });

  it("an error before the session is live fails it; a refused sign-in never opens a socket", async () => {
    const t = setup();
    await t.session.start();
    t.sockets[0].server({ type: "error", message: "voice session: not signed in" });
    expect(t.session.getState()).toMatchObject({ status: "error", error: "voice session: not signed in" });

    const bad = setup({
      protocols: async () => {
        throw new Error("no session");
      },
    });
    await bad.session.start();
    expect(bad.sockets).toHaveLength(0);
    expect(bad.session.getState()).toMatchObject({ status: "error", error: "Not signed in: no session" });
  });
});
