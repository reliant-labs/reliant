// Copyright (c) 2026 Reliant Labs

/**
 * The browser side of control-plane's voice session (/v1/voice/session)
 * against a fake WebSocket: no network, no Web Audio. Each test plays the
 * server's side of the protocol (control-plane internal/voicesession).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { micProblemOf } from "../audio";
import { bearerProtocols, buildSettings, DEFAULT_TUNING, voiceSessionUrl } from "../voiceProtocol";
import { VoiceSession, summarizeLatency, type SpokenTurn, type ToolRunner } from "../voiceSession";
import { FakeAudio, SESSION_EVENT, deniedError, flush, socketFactory } from "./fakes";

const URL_ = "wss://api.example.com/v1/voice/session";

function setup(opts: { run?: ToolRunner["run"]; protocols?: () => Promise<string[]> } = {}) {
  const clock = { now: 0 };
  const { sockets, create } = socketFactory();
  const audio = new FakeAudio(clock);
  const run = vi.fn(opts.run ?? (async () => '{"ok":true}'));
  const turns: SpokenTurn[] = [];
  const onMicReady = vi.fn();
  const session = new VoiceSession({
    url: URL_,
    protocols: opts.protocols ?? (async () => bearerProtocols("session-jwt")),
    createSocket: create,
    audio,
    tools: { definitions: [{ name: "spawn_status", description: "d", parameters: { type: "object" } }], run },
    prompt: "be brief",
    greeting: "Hi.",
    now: () => clock.now,
    wallNow: () => 1_000_000,
    onMicReady,
    onTurn: (t) => turns.push(t),
  });
  return { clock, sockets, audio, run, session, turns, onMicReady };
}

async function connect(t: ReturnType<typeof setup>) {
  await t.session.start();
  const ws = t.sockets[0];
  ws.server(SESSION_EVENT);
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

  it("classifies getUserMedia failures", () => {
    expect(micProblemOf(deniedError())).toBe("denied");
    expect(micProblemOf(Object.assign(new Error("x"), { name: "NotFoundError" }))).toBe("missing");
    expect(micProblemOf(new Error("busy"))).toBe("unavailable");
  });
});

describe("VoiceSession", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  it("releases capture acquired after hang-up during the permission prompt", async () => {
    const t = setup();
    let grant!: () => void;
    let trackLive = false;
    let contextsOpen = false;
    t.audio.startCapture = async () => {
      await new Promise<void>((resolve) => { grant = resolve; });
      trackLive = true;
      contextsOpen = true;
    };
    t.audio.stopCapture = () => { trackLive = false; };
    t.audio.close = () => { contextsOpen = false; };
    const starting = t.session.start();
    t.session.stop();
    grant();
    await starting;
    expect(trackLive).toBe(false);
    expect(contextsOpen).toBe(false);
    expect(t.onMicReady).not.toHaveBeenCalled();
    expect(t.sockets).toHaveLength(0);
    expect(t.session.getState().status).toBe("ended");
  });

  it("opens the mic first, then authenticates with the bearer subprotocol, sends settings, and streams the mic once ready", async () => {
    const t = setup();
    await t.session.start();
    expect(t.onMicReady).toHaveBeenCalledTimes(1);
    const ws = t.sockets[0];
    expect(ws.url).toBe(URL_);
    expect(ws.protocols).toEqual(["bearer", "session-jwt"]);
    expect(ws.sent).toHaveLength(0);

    ws.server(SESSION_EVENT);
    const [settings] = ws.json();
    expect(settings).toMatchObject({ type: "settings", prompt: "be brief", greeting: "Hi." });
    expect((settings.tools as Array<{ name: string }>)[0].name).toBe("spawn_status");
    expect(t.session.getState()).toMatchObject({ model: expect.stringContaining("claude-haiku-4-5"), maxSessionSeconds: 1800 });

    t.audio.mic(10);
    expect(ws.pcmFrames()).toBe(0); // the mic is open, but nothing goes up before ready
    ws.server({ type: "ready" });
    await flush();
    expect(t.session.getState()).toMatchObject({ status: "live", liveAt: 1_000_000 });
    t.audio.mic(20);
    expect(ws.pcmFrames()).toBe(1);
  });

  it("a refused microphone ends the attempt before any socket opens", async () => {
    const t = setup();
    t.audio.refuse = deniedError();
    await t.session.start();
    expect(t.sockets).toHaveLength(0);
    expect(t.onMicReady).not.toHaveBeenCalled();
    expect(t.session.getState()).toMatchObject({ status: "error", micProblem: "denied" });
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
    expect(t.session.getState().agentSpeaking).toBe(true);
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

  it("barge-in: drops playback at once and reports how much played; turn_cut records what was heard, and only that is saved", async () => {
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
    expect(t.turns).toEqual([
      { speaker: "person", text: "Tell me everything", cut: false },
      { speaker: "agent", text: "First thing.", cut: true },
    ]);
  });

  it("saves turns in spoken order: a reply once its audio has played out, never the greeting", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "agent_text", turn_id: 1, kind: "greeting", text: "Hi." });
    ws.server({ type: "audio_start", turn_id: 1, kind: "greeting" });
    ws.audio(48 * 100);
    ws.server({ type: "agent_done", turn_id: 1 });
    ws.server({ type: "user_turn", turn_id: 2, text: "What's the capital of France?", eager: false });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Paris." });
    ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
    ws.audio(48 * 400); // plays until ~520
    ws.server({ type: "agent_done", turn_id: 2 });
    ws.server({ type: "user_turn", turn_id: 3, text: "Thanks", eager: false });
    // The greeting and the reply are still playing: what was said after them waits.
    expect(t.turns).toEqual([]);
    await vi.advanceTimersByTimeAsync(1000);
    expect(t.turns).toEqual([
      { speaker: "person", text: "What's the capital of France?", cut: false },
      { speaker: "agent", text: "Paris.", cut: false },
      { speaker: "person", text: "Thanks", cut: false },
    ]);
  });

  it("hanging up saves what the agent was in the middle of saying", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "user_turn", turn_id: 2, text: "Go on", eager: false });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Sure, so" });
    t.session.stop();
    expect(t.session.getState().status).toBe("ended");
    expect(t.turns.at(-1)).toEqual({ speaker: "agent", text: "Sure, so", cut: false });
    expect(ws.closed).toEqual({ code: 1000, reason: "call ended" });
    expect(t.audio.onFrame).toBeNull(); // mic released
  });

  it("runs a tool call in the browser and returns its result", async () => {
    const t = setup({ run: async () => '{"chats":[]}' });
    const ws = await connect(t);
    ws.server({ type: "tool_call", turn_id: 2, id: "call_1", name: "spawn_status", arguments: "{}" });
    await flush();
    expect(t.run).toHaveBeenCalledWith("spawn_status", "{}");
    expect(ws.json().at(-1)).toEqual({ type: "tool_result", id: "call_1", content: '{"chats":[]}' });
    expect(t.session.getState().tools[0]).toMatchObject({ name: "spawn_status", status: "ok" });
  });

  it("narrate asks the server to speak; the narration leaves the queue when it is spoken and is saved as an agent turn", async () => {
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
    ws.server({ type: "agent_done", turn_id: 5 });
    expect(summarizeLatency(t.session.getState().turns).count).toBe(0);
    await vi.advanceTimersByTimeAsync(1000);
    expect(t.turns).toEqual([{ speaker: "agent", text: "The deploy chat finished.", cut: false }]);
  });

  it("an error before the session is live fails it with its code; a refused sign-in never opens a socket", async () => {
    const t = setup();
    await t.session.start();
    t.sockets[0].server({ type: "error", message: "Your credit is used up.", code: "credit_exhausted" });
    expect(t.session.getState()).toMatchObject({ status: "error", error: "Your credit is used up.", errorCode: "credit_exhausted" });

    const bad = setup({
      protocols: async () => {
        throw new Error("no session");
      },
    });
    await bad.session.start();
    expect(bad.sockets).toHaveLength(0);
    expect(bad.session.getState()).toMatchObject({ status: "error", error: "Not signed in: no session" });
  });

  it.each(["credit_exhausted", "spend_cap_reached", "no_billing_org", "concurrent_limit", "unavailable"])(
    "a 1008 close names the start error %s even without an error event",
    async (code) => {
      const t = setup();
      await t.session.start();
      t.sockets[0].serverClose(1008, code);
      expect(t.session.getState()).toMatchObject({ status: "error", errorCode: code });
    },
  );

  it("ended: the server's notice is saved as an agent turn, plays out, and the call ends", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "user_turn", turn_id: 2, text: "Keep going", eager: false });
    ws.server({ type: "agent_text", turn_id: 9, kind: "notice", text: "Your credit ran out, so I have to stop here." });
    ws.server({ type: "audio_start", turn_id: 9, kind: "notice" });
    ws.audio(48 * 2000);
    ws.server({ type: "agent_done", turn_id: 9 });
    ws.server({ type: "ended", reason: "credit_exhausted", message: "Your credit ran out." });
    ws.serverClose(1000);
    expect(t.session.getState()).toMatchObject({ status: "ended", ended: { reason: "credit_exhausted", message: "Your credit ran out." } });
    expect(t.audio.interrupts).toBe(0); // the notice finishes playing
    expect(t.turns).toEqual([
      { speaker: "person", text: "Keep going", cut: false },
      { speaker: "agent", text: "Your credit ran out, so I have to stop here.", cut: false },
    ]);
    // A notice is not a reply.
    expect(summarizeLatency(t.session.getState().turns).count).toBe(0);
  });
});
