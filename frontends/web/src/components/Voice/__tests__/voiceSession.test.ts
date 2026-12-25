// Copyright (c) 2026 Reliant Labs

/**
 * The browser side of control-plane's voice session (/v1/voice/session)
 * against a fake WebSocket: no network, no Web Audio. Each test plays the
 * server's side of the protocol (control-plane internal/voicesession).
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { micProblemOf } from "../audio";
import { createLightTools } from "../lightTools";
import { bearerProtocols, boundedHistory, buildSettings, DEFAULT_TUNING, resumeSessionUrl, voiceSessionUrl, type HistoryLine } from "../voiceProtocol";
import { VoiceSession, summarizeLatency, type SpokenTurn, type ToolRunner, type TranscriptEntry } from "../voiceSession";
import { callProblem } from "../callProblem";
import { FakeAudio, SESSION_EVENT, deniedError, flush, socketFactory, type FakeSocket } from "./fakes";

const URL_ = "wss://api.example.com/v1/voice/session";

function setup(opts: { run?: ToolRunner["run"]; protocols?: () => Promise<string[]>; prompt?: (said: HistoryLine[]) => Promise<string> } = {}) {
  const clock = { now: 0 };
  const { sockets, create } = socketFactory();
  const audio = new FakeAudio(clock);
  const run = vi.fn<ToolRunner["run"]>(opts.run ?? (async () => ({ content: '{"ok":true}' })));
  const personSpoke = vi.fn();
  const untrustedText = vi.fn();
  const prepare = vi.fn(async () => ({ definitions: [{ name: "spawn_status", description: "d", parameters: { type: "object" } }], instructions: "" }));
  const turns: SpokenTurn[] = [];
  const onMicReady = vi.fn();
  let wall = 1_000_000;
  let key = 0;
  const session = new VoiceSession({
    url: URL_,
    protocols: opts.protocols ?? (async () => bearerProtocols("session-jwt")),
    createSocket: create,
    audio,
    tools: { prepare, run, personSpoke, untrustedText, displayName: () => "Check a sub-agent" },
    prompt: opts.prompt ?? "be brief",
    greeting: "Hi.",
    now: () => clock.now,
    wallNow: () => wall,
    newKey: () => `key-${++key}`,
    onMicReady,
    onTurn: (t) => turns.push(t),
  });
  /** Moves the wall clock with the fake timers. */
  const pass = async (ms: number) => {
    wall += ms;
    await vi.advanceTimersByTimeAsync(ms);
  };
  return { clock, sockets, audio, run, prepare, personSpoke, untrustedText, session, turns, onMicReady, pass };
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
    await flush(); // the tools are listed first
    const [settings] = ws.json();
    expect(settings).toMatchObject({ type: "settings", prompt: "be brief", greeting: "Hi." });
    expect((settings.tools as Array<{ name: string }>)[0].name).toBe("spawn_status");
    expect(t.session.getState()).toMatchObject({ model: expect.stringContaining("claude-haiku-4-5"), maxSessionSeconds: 1800 });

    t.audio.mic(10);
    expect(ws.pcmFrames()).toBe(0); // the server drops what comes before ready, so it is kept here
    ws.server({ type: "ready" });
    await flush();
    expect(t.session.getState()).toMatchObject({ status: "live", liveAt: 1_000_000 });
    t.audio.mic(20);
    expect(ws.pcmFrames()).toBe(2);
  });

  describe("what is said before the server is ready", () => {
    /** One 20 ms frame holding `n`. */
    const say = (t: ReturnType<typeof setup>, n: number) => t.audio.onFrame?.({ pcm: new Int16Array(320).fill(n).buffer, rms: 0.3, at: t.clock.now + 20 });
    const heard = (ws: { sent: Array<string | ArrayBuffer> }) => ws.sent.flatMap((d) => (d instanceof ArrayBuffer ? [new Int16Array(d)[0]] : []));
    /** The server took the call; its tools are still being listed. */
    async function taken(t: ReturnType<typeof setup>) {
      await t.session.start();
      expect(t.session.getState().hearing).toBe(false); // the server may still refuse the call
      t.sockets[0].server(SESSION_EVENT);
      await flush();
      return t.sockets[0];
    }

    it("is sent once, in the order it was said, before what is said next", async () => {
      const t = setup();
      const ws = await taken(t);
      expect(t.session.getState()).toMatchObject({ status: "connecting", hearing: true });
      for (const n of [1, 2, 3]) say(t, n);
      expect(heard(ws)).toEqual([]);
      ws.server({ type: "ready" });
      say(t, 4);
      expect(heard(ws)).toEqual([1, 2, 3, 4]);
      ws.server({ type: "ready" });
      expect(heard(ws)).toEqual([1, 2, 3, 4]);
    });

    it.each([1, 8])("delivers %s quiet speech frames without room samples across ready, once and in order", async (count) => {
      const t = setup();
      const ws = await taken(t);
      const quietWord = (n: number) => t.audio.onFrame?.({ pcm: new Int16Array(1024).fill(n).buffer, rms: 0.01 + 0.0005 * Math.sin(n), at: n * 64 });
      for (let n = 1; n <= count; n++) quietWord(n);
      expect(heard(ws)).toEqual([]);
      ws.server({ type: "ready" });
      expect(heard(ws)).toEqual([]); // it could be the room: a little more sound will tell
      for (let n = count + 1; n <= 40; n++) quietWord(n);
      expect(heard(ws)).toEqual(Array.from({ length: 40 }, (_, i) => i + 1));
      ws.server({ type: "ready" });
      expect(heard(ws)).toEqual(Array.from({ length: 40 }, (_, i) => i + 1));
    });

    describe("a second of steady noise when the server is ready", () => {
      const mic = (t: ReturnType<typeof setup>, n: number, rms: number, at = t.clock.now + 64) => t.audio.onFrame?.({ pcm: new Int16Array(1024).fill(n).buffer, rms, at });
      const NOISE = 0.007;
      async function waiting() {
        const t = setup();
        const ws = await taken(t);
        for (let n = 1; n <= 16; n++) mic(t, n, NOISE);
        ws.server({ type: "ready" });
        expect(t.session.getState()).toMatchObject({ status: "live", hearing: true });
        expect(heard(ws)).toEqual([]);
        return { t, ws };
      }

      it("waits for what follows: speech goes at once with a third of a second before it, in order and once", async () => {
        const { t, ws } = await waiting();
        mic(t, 17, NOISE);
        expect(heard(ws)).toEqual([]);
        mic(t, 18, 0.09);
        expect(heard(ws)).toEqual([13, 14, 15, 16, 17, 18]);
        for (const n of [19, 20]) mic(t, n, NOISE);
        expect(heard(ws)).toEqual([13, 14, 15, 16, 17, 18, 19, 20]);
      });

      it("muting sends what a listening call has heard, then silence", async () => {
        const { t, ws } = await waiting();
        mic(t, 17, NOISE);
        t.session.setMuted(true);
        const all = Array.from({ length: 17 }, (_, i) => i + 1);
        expect(heard(ws)).toEqual(all);
        mic(t, 18, 0.09);
        expect(heard(ws)).toEqual([...all, 0]);
      });

      it("a frame from before unmuting is silence, in its place", async () => {
        const t = setup();
        const ws = await taken(t);
        t.session.setMuted(true);
        t.session.setMuted(false);
        mic(t, 1, NOISE);
        ws.server({ type: "ready" });
        mic(t, 2, 0.09, t.clock.now);
        mic(t, 3, 0.09);
        expect(heard(ws)).toEqual([1, 0, 3]);
      });

      it("hanging up sends nothing more", async () => {
        const { t, ws } = await waiting();
        t.session.stop();
        expect(heard(ws)).toEqual([]);
        expect(t.session.getState()).toMatchObject({ status: "ended", unheard: false });
      });

      it("a connection that drops meanwhile: the next one gets it, once", async () => {
        const { t, ws } = await waiting();
        ws.serverClose(1006);
        await t.pass(250);
        t.sockets[1].server({ ...SESSION_EVENT, resumed: true });
        t.sockets[1].server({ type: "ready" });
        mic(t, 17, 0.09);
        expect(heard(ws)).toEqual([]);
        expect(heard(t.sockets[1])).toEqual([12, 13, 14, 15, 16, 17]);
      });

      it.each([2, 3])("keeps resolved speech when the socket is at state %s before its close event", async (state) => {
        const { t, ws } = await waiting();
        ws.readyState = state;
        mic(t, 17, 0.09); // resolves the held audio before the close event arrives
        mic(t, 18, 0.09);
        expect(heard(ws)).toEqual([]);
        ws.serverClose(1006);
        await t.pass(250);
        const next = t.sockets[1];
        next.server({ ...SESSION_EVENT, resumed: true });
        next.server({ type: "ready" });
        mic(t, 19, 0.09);
        expect(heard(ws)).toEqual([]);
        expect(heard(next)).toEqual([12, 13, 14, 15, 16, 17, 18, 19]);
      });

      it.each(["held", "sent", "muted"] as const)("reports unheard only for audio still held when reconnects run out (%s)", async (outcome) => {
        const { t, ws } = await waiting();
        if (outcome === "sent") mic(t, 17, 0.09);
        if (outcome === "muted") t.session.setMuted(true);
        ws.serverClose(1006);
        await t.pass(250);
        expect(t.sockets).toHaveLength(2);
        await t.pass(60_000); // no further session event; retries never become ready
        expect(t.session.getState()).toMatchObject({ status: "ended", lost: true, unheard: outcome === "held" });
        if (outcome === "held") {
          expect(heard(ws)).toEqual([]);
          expect(callProblem(t.session.getState(), { electron: false, mac: false })?.detail).toContain("Nothing you said after the connection dropped was heard.");
        }
      });
    });

    it("the first words, said while it still says Connecting, are kept too", async () => {
      const t = setup();
      await t.session.start();
      say(t, 1);
      t.sockets[0].server(SESSION_EVENT);
      say(t, 2);
      t.sockets[0].server({ type: "ready" });
      expect(heard(t.sockets[0])).toEqual([1, 2]);
    });

    it("a call refused before it said it listens only says why", async () => {
      const t = setup();
      await t.session.start();
      say(t, 1);
      t.sockets[0].server({ type: "error", code: "credit_exhausted", message: "Out of credit." });
      expect(t.session.getState()).toMatchObject({ status: "error", unheard: false });
    });

    it("30 seconds are kept; from then on the call no longer says it listens, until it is ready", async () => {
      const t = setup();
      const ws = await taken(t);
      for (let n = 0; n < 1499; n++) say(t, n);
      expect(t.session.getState().hearing).toBe(true);
      say(t, 1499);
      expect(t.session.getState().hearing).toBe(false);
      say(t, 5000);
      ws.server({ type: "ready" });
      expect(t.session.getState().hearing).toBe(true);
      expect(heard(ws)).toEqual(Array.from({ length: 1500 }, (_, n) => n));
    });

    it("silence is not sent, and what the mic hears once it is ready always is", async () => {
      const t = setup();
      const ws = await taken(t);
      const quiet = (n: number) => t.audio.onFrame?.({ pcm: new Int16Array(320).fill(n).buffer, rms: 0.0005, at: 0 });
      for (let n = 0; n < 200; n++) quiet(1);
      ws.server({ type: "ready" });
      expect(heard(ws)).toEqual([]);
      quiet(2);
      expect(heard(ws)).toEqual([2]);
    });

    it("muting throws it away at once, and keeps nothing until unmuted", async () => {
      const t = setup();
      const ws = await taken(t);
      say(t, 1);
      t.session.setMuted(true);
      say(t, 2);
      t.session.setMuted(false);
      say(t, 3);
      ws.server({ type: "ready" });
      expect(heard(ws)).toEqual([3]);
    });

    it("hanging up throws it away: nothing goes up, even if the server says ready after", async () => {
      const t = setup();
      const ws = await taken(t);
      say(t, 1);
      t.session.stop();
      ws.server({ type: "ready" });
      expect(heard(ws)).toEqual([]);
      expect(t.session.getState()).toMatchObject({ status: "ended", hearing: false, unheard: false });
      expect(t.turns).toEqual([]);
    });

    it.each([
      ["refused", (ws: FakeSocket) => ws.server({ type: "error", code: "credit_exhausted", message: "Out of credit." })],
      ["closed", (ws: FakeSocket) => ws.serverClose(1006)],
    ])("a call %s before it is ready says it was not heard, and keeps nothing for the next", async (_how, breaks) => {
      const t = setup();
      const ws = await taken(t);
      say(t, 1);
      breaks(ws);
      expect(t.session.getState()).toMatchObject({ status: "error", hearing: false, unheard: true });
      expect(callProblem(t.session.getState(), { electron: false, mac: false })?.detail).toContain("nothing you said was heard");
      await t.session.start();
      expect(t.session.getState().unheard).toBe(false);
      t.sockets[1].server(SESSION_EVENT);
      t.sockets[1].server({ type: "ready" });
      expect(heard(t.sockets[1])).toEqual([]);
    });

    it("a reconnect that drops again before it is ready: the next one gets it, once", async () => {
      const t = setup();
      const ws = await connect(t);
      ws.serverClose(1006);
      say(t, 1); // the call says Reconnecting
      expect(t.session.getState().hearing).toBe(false);
      await t.pass(250);
      t.sockets[1].server({ ...SESSION_EVENT, resumed: true });
      say(t, 2);
      expect(t.session.getState()).toMatchObject({ status: "reconnecting", hearing: true });
      t.sockets[1].serverClose(1006);
      expect(t.session.getState().hearing).toBe(false);
      await t.pass(1000);
      t.sockets[2].server({ ...SESSION_EVENT, resumed: true });
      say(t, 3);
      t.sockets[2].server({ type: "ready" });
      expect(heard(t.sockets[1])).toEqual([]);
      expect(heard(t.sockets[2])).toEqual([2, 3]);
    });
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
    expect(t.turns).toMatchObject([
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
    expect(t.turns).toMatchObject([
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
    ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
    ws.audio(48 * 500);
    ws.server({ type: "agent_done", turn_id: 2 });
    t.clock.now = 600; // it has sounded, and the turn is not finished yet
    await vi.advanceTimersByTimeAsync(100);
    t.session.stop();
    expect(t.session.getState().status).toBe("ended");
    expect(t.turns.at(-1)).toMatchObject({ speaker: "agent", text: "Sure, so", cut: false });
    expect(ws.closed).toEqual({ code: 1000, reason: "call ended" });
    expect(t.audio.onFrame).toBeNull(); // mic released
  });

  it("runs a tool call in the browser and returns its result", async () => {
    const t = setup({ run: async () => ({ content: '{"chats":[]}', class: "untrusted_read" }) });
    const ws = await connect(t);
    ws.server({ type: "tool_call", turn_id: 2, id: "call_1", name: "spawn_status", arguments: "{}" });
    await flush();
    expect(t.run).toHaveBeenCalledWith("spawn_status", "{}");
    expect(ws.json().at(-1)).toEqual({ type: "tool_result", id: "call_1", content: '{"chats":[]}', class: "untrusted_read" });
    expect(t.session.getState().tools[0]).toMatchObject({ name: "spawn_status", status: "ok" });
  });

  it("sends each tool's class and whether it is withheld, and none for a tool that names no class", () => {
    const tool = { description: "d", parameters: {} };
    const s = buildSettings({ prompt: "p", tuning: DEFAULT_TUNING, functions: [{ ...tool, name: "a", class: "action", withheldAfterUntrusted: true, displayName: "Do it" }, { ...tool, name: "b", class: "untrusted_read" }, { ...tool, name: "c" }] });
    expect(s.tools).toEqual([
      { ...tool, name: "a", class: "action", withheld_after_untrusted: true },
      { ...tool, name: "b", class: "untrusted_read", withheld_after_untrusted: false },
      { ...tool, name: "c" },
    ]);
  });

  describe("typed lines", () => {
    const NEW_SERVER = { ...SESSION_EVENT, resumed: false };
    async function live(t: ReturnType<typeof setup>) {
      await t.session.start();
      const ws = t.sockets[0];
      ws.server(NEW_SERVER);
      await flush();
      ws.server({ type: "ready" });
      return ws;
    }

    it("go to the voice agent, show at once, and are saved as the person's turn once the server has them", async () => {
      const t = setup();
      const ws = await live(t);
      expect(t.session.typeText("  Tell the checkout chat to add tests ")).toBe(true);
      const sent = ws.json().at(-1)!;
      expect(sent).toMatchObject({ type: "user_text", text: "Tell the checkout chat to add tests" });
      expect(t.session.getState().transcript.at(-1)).toMatchObject({ role: "user", key: sent.client_turn_id, pending: true });
      expect(t.turns).toEqual([]);
      ws.server({ type: "user_turn", turn_id: 2, text: "Tell the checkout chat to add tests", eager: false, typed: true, client_turn_id: sent.client_turn_id });
      expect(t.turns).toEqual([{ key: sent.client_turn_id, speaker: "person", text: "Tell the checkout chat to add tests", cut: false }]);
      expect(t.session.getState().transcript).toHaveLength(1); // the same line, not a second one
      expect(t.personSpoke).toHaveBeenCalledTimes(1);
    });

    it("typed over the agent: the cut reply is saved before the line", async () => {
      const t = setup();
      const ws = await live(t);
      ws.server({ type: "agent_text", turn_id: 1, kind: "reply", text: "First. Second." });
      ws.server({ type: "audio_start", turn_id: 1, kind: "reply" });
      ws.audio(48 * 1000);
      t.session.typeText("Wait");
      const id = ws.json().at(-1)!.client_turn_id;
      ws.server({ type: "barge_in", turn_id: 1 });
      ws.server({ type: "turn_cut", turn_id: 1, heard: "First.", generated: "First. Second.", played_ms: 300 });
      ws.server({ type: "user_turn", turn_id: 2, text: "Wait", eager: false, typed: true, client_turn_id: id });
      expect(t.turns.map((x) => x.text)).toEqual(["First.", "Wait"]);
    });

    it("one the server did not take before the connection dropped is sent again, and not told as history too", async () => {
      const t = setup();
      const ws = await live(t);
      ws.server({ type: "user_turn", turn_id: 1, text: "Hello", eager: false });
      t.session.typeText("Are you there?");
      const id = ws.json().at(-1)!.client_turn_id;
      ws.serverClose(1006);
      expect(t.session.typeText("And this")).toBe(true); // typed while it reconnects
      await t.pass(300);
      const next = t.sockets[1];
      next.server({ ...SESSION_EVENT, session_id: "s2", resumed: true });
      await flush();
      next.server({ type: "ready" });
      expect(next.json().find((m) => m.type === "settings")?.history).toEqual([{ role: "user", content: "Hello" }]);
      expect(next.json().filter((m) => m.type === "user_text").map((m) => m.text)).toEqual(["Are you there?", "And this"]);
      expect(next.json().find((m) => m.type === "user_text")?.client_turn_id).toBe(id);
      expect(t.prepare).toHaveBeenCalledTimes(2); // the tools are listed again
    });

    it("hanging up before the server took one still saves it", async () => {
      const t = setup();
      await live(t);
      t.session.typeText("Never answered");
      t.session.stop();
      expect(t.turns.map((x) => x.text)).toEqual(["Never answered"]);
    });

    it("are refused by a call that cannot take them: an older server, or a line too long", async () => {
      const old = setup();
      await connect(old);
      expect(old.session.typeText("Hi")).toBe(false);
      const t = setup();
      await live(t);
      expect(t.session.typeText("x".repeat(4001))).toBe(false);
      expect(t.session.getState().transcript).toEqual([]);
    });
  });

  it("a call the server refused itself is not run, answered or shown", async () => {
    const t = setup();
    const ws = await connect(t);
    const before = ws.json().length;
    ws.server({ type: "tool_refused", turn_id: 2, id: "call_1", name: "send_to_chat", reason: "untrusted_content" });
    await flush();
    expect(t.run).not.toHaveBeenCalled();
    expect(ws.json()).toHaveLength(before);
    expect(t.session.getState()).toMatchObject({ tools: [], warnings: [] });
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
    expect(t.turns).toMatchObject([{ speaker: "agent", text: "The deploy chat finished.", cut: false }]);
  });

  it("a spoken update is told to the tools as others' words when it is sent, sent again, and when it is spoken after the person spoke", async () => {
    const t = setup();
    const ws = await connect(t);
    t.session.narrate("The poem is done.");
    expect(t.untrustedText).toHaveBeenCalledTimes(1);
    ws.server({ type: "user_turn", turn_id: 1, text: "Start another.", eager: false });
    expect(t.untrustedText.mock.invocationCallOrder[0]).toBeLessThan(t.personSpoke.mock.invocationCallOrder[0]);
    ws.server({ type: "agent_text", turn_id: 2, kind: "narration", text: "The poem" });
    ws.server({ type: "agent_text", turn_id: 2, kind: "narration", text: " is done." });
    expect(t.untrustedText).toHaveBeenCalledTimes(2);

    t.session.narrate("The build is done.");
    ws.serverClose(1006);
    await t.pass(300);
    t.sockets[1].server({ ...SESSION_EVENT, resumed: true });
    await flush();
    t.sockets[1].server({ type: "ready" });
    expect(t.untrustedText).toHaveBeenCalledTimes(4);
  });

  describe("an update that arrives while the person is being answered", () => {
    const narrated = (ws: { json(): Record<string, unknown>[] }) => ws.json().filter((m) => m.type === "narrate").map((m) => m.text);

    /** A session on the real tools, one action among them, as the call makes it. */
    async function withAction() {
      const spawn = vi.fn(async () => ({ content: '{"ok":true}' }));
      const tools = createLightTools({ chatId: async () => "chat-1", client: { spawn }, fallback: [{ name: "spawn", description: "", parameters: {}, class: "action", withheldAfterUntrusted: true }], shared: async () => false });
      const t = setup({ run: (name, args) => tools.run(name, args) });
      t.prepare.mockImplementation(() => tools.prepare() as never);
      t.personSpoke.mockImplementation(() => tools.personSpoke());
      t.untrustedText.mockImplementation(() => tools.untrustedText());
      return { ...t, spawn, ws: await connect(t) };
    }
    const act = async (ws: Awaited<ReturnType<typeof withAction>>["ws"], turn: number) => {
      ws.server({ type: "tool_call", turn_id: turn, id: `call_${turn}`, name: "spawn", arguments: "{}" });
      await flush();
      await flush();
    };

    it("does not stop what they asked for: the action runs once, and the update is said after it", async () => {
      const t = await withAction();
      t.ws.server({ type: "user_turn", turn_id: 1, text: "Run echo harbor too.", eager: false });
      t.session.narrate("The first command finished.");
      await act(t.ws, 1);
      expect(t.spawn).toHaveBeenCalledTimes(1);
      t.ws.server({ type: "agent_done", turn_id: 1 }); // its follow-up is still to come
      expect(narrated(t.ws)).toEqual([]);
      t.ws.server({ type: "agent_text", turn_id: 2, kind: "followup", text: "On it." });
      t.ws.server({ type: "agent_done", turn_id: 2 });
      expect(narrated(t.ws)).toEqual(["The first command finished."]);
      // From the moment it is sent, nothing acts until the person speaks.
      await act(t.ws, 2);
      expect(t.spawn).toHaveBeenCalledTimes(1);
      t.ws.server({ type: "agent_text", turn_id: 3, kind: "narration", text: "It finished." });
      await act(t.ws, 3);
      expect(t.spawn).toHaveBeenCalledTimes(1);
      t.ws.server({ type: "user_turn", turn_id: 4, text: "Again.", eager: false });
      await act(t.ws, 4);
      expect(t.spawn).toHaveBeenCalledTimes(2);
    });

    it("goes out in the gap before their next turn, in order, and does not stop that turn's action", async () => {
      const t = await withAction();
      t.ws.server({ type: "user_turn", turn_id: 1, text: "One.", eager: false });
      t.session.narrate("First.");
      t.session.narrate("Second.");
      t.ws.server({ type: "user_turn", turn_id: 2, text: "Two.", eager: false }); // over the reply
      expect(narrated(t.ws)).toEqual(["First.", "Second."]);
      await act(t.ws, 2);
      expect(t.spawn).toHaveBeenCalledTimes(1);
    });

    it("goes out when the reply is cut, after a refused call's question, and after 45 s whatever happens", async () => {
      const t = await withAction();
      t.ws.server({ type: "user_turn", turn_id: 1, text: "One.", eager: false });
      t.session.narrate("Cut.");
      t.ws.server({ type: "turn_cut", turn_id: 1, heard: "", generated: "" });
      expect(narrated(t.ws)).toEqual(["Cut."]);

      t.ws.server({ type: "user_turn", turn_id: 2, text: "Two.", eager: false });
      t.session.narrate("Refused.");
      t.ws.server({ type: "tool_refused", turn_id: 2, id: "call_r", name: "spawn", reason: "untrusted_content" });
      t.ws.server({ type: "agent_done", turn_id: 2 });
      expect(narrated(t.ws)).toHaveLength(1);
      t.ws.server({ type: "agent_done", turn_id: 3 });
      expect(narrated(t.ws)).toHaveLength(2);

      t.ws.server({ type: "user_turn", turn_id: 4, text: "Three.", eager: false });
      t.session.narrate("Late.");
      await t.pass(44_000);
      expect(narrated(t.ws)).toHaveLength(2);
      await t.pass(1_100);
      expect(narrated(t.ws)).toHaveLength(3);
    });

    it("is dropped when what it asks for is settled meanwhile, but not once the server has it", async () => {
      const t = setup();
      const ws = await connect(t);
      t.session.narrate("Sent.", "q-0");
      t.session.dropNarration("q-0");
      expect(t.session.getState().narrationQueue).toHaveLength(1); // it is still to be said
      ws.server({ type: "user_turn", turn_id: 1, text: "One.", eager: false });
      t.session.narrate("A question.", "q-1");
      t.session.narrate("The build is done.");
      t.session.dropNarration("q-1");
      ws.server({ type: "agent_done", turn_id: 1 });
      expect(narrated(ws)).toEqual(["Sent.", "The build is done."]);
    });

    it("goes to the next connection once when this one drops, and nowhere after a hang-up", async () => {
      const t = setup();
      const ws = await connect(t);
      ws.server({ type: "user_turn", turn_id: 1, text: "One.", eager: false });
      t.session.narrate("The poem is done.");
      ws.serverClose(1006);
      await t.pass(300);
      const next = t.sockets[1];
      next.server({ ...SESSION_EVENT, resumed: true });
      await flush();
      next.server({ type: "ready" });
      expect([narrated(ws), narrated(next)]).toEqual([[], ["The poem is done."]]);
      next.server({ type: "user_turn", turn_id: 1, text: "Two.", eager: false });
      t.session.narrate("The build is done.");
      t.session.stop();
      await t.pass(60_000);
      expect(narrated(next)).toEqual(["The poem is done."]);
    });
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
    expect(t.turns).toMatchObject([
      { speaker: "person", text: "Keep going", cut: false },
      { speaker: "agent", text: "Your credit ran out, so I have to stop here.", cut: false },
    ]);
    // A notice is not a reply.
    expect(summarizeLatency(t.session.getState().turns).count).toBe(0);
  });

  it("a turn keeps one key from its first partial to its saved turn", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "user_partial", text: "what's the" });
    const key = t.session.getState().partialKey;
    expect(key).toBeTruthy();
    ws.server({ type: "user_partial", text: "what's the capital" });
    expect(t.session.getState().partialKey).toBe(key);
    ws.server({ type: "user_turn", turn_id: 2, text: "What's the capital?", eager: false });
    expect(t.session.getState()).toMatchObject({ partial: "", partialKey: null });
    expect(t.turns).toEqual([{ key, speaker: "person", text: "What's the capital?", cut: false }]);
    ws.server({ type: "user_partial", text: "and" });
    expect(t.session.getState().partialKey).not.toBe(key);
  });

  it("reveals a reply as it is spoken, whole words at a time, not as it is generated", async () => {
    const t = setup();
    const ws = await connect(t);
    const text = "One two three four five six seven eight nine ten.";
    const entry = () => t.session.getState().transcript.at(-1) as Extract<TranscriptEntry, { role: "agent" }>;
    ws.server({ type: "user_turn", turn_id: 2, text: "Count", eager: false });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text });
    expect(entry()).toMatchObject({ spokenChars: 0, open: true }); // generated, not heard yet
    ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
    ws.audio(48 * 4000); // sounds 20 → 4020
    ws.server({ type: "agent_done", turn_id: 2 });
    t.clock.now = 2020; // halfway
    await vi.advanceTimersByTimeAsync(100);
    const half = text.slice(0, entry().spokenChars);
    expect(half.length).toBeGreaterThan(15);
    expect(half.length).toBeLessThan(35);
    expect(text[half.length]).toBe(" "); // never mid-word
    t.clock.now = 4300;
    await vi.advanceTimersByTimeAsync(5000);
    expect(entry()).toMatchObject({ spokenChars: text.length, open: false, cut: false });
  });

  it("hanging up before a reply has begun to sound saves nothing of it, and it does not count as said", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "user_turn", turn_id: 2, text: "Go on", eager: false });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Nobody heard this." });
    t.session.stop();
    expect(t.turns).toMatchObject([{ speaker: "person", text: "Go on" }]);
    expect(t.session.getState().transcript.at(-1)).toMatchObject({ role: "agent", open: false, cut: true, heardChars: 0 });
  });

  it("hanging up mid-reply saves what was heard, marked cut", async () => {
    const t = setup();
    const ws = await connect(t);
    ws.server({ type: "user_turn", turn_id: 2, text: "Go on", eager: false });
    ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "The first part was said. The second part was not said at all, it was only written." });
    ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
    ws.audio(48 * 5000);
    t.clock.now = 1020; // one second of it
    t.session.stop();
    const saved = t.turns.at(-1)!;
    expect(saved).toMatchObject({ speaker: "agent", cut: true });
    expect("The first part was said. The second").toContain(saved.text);
    expect(saved.text.length).toBeGreaterThan(5);
  });

  it("muted: silence goes up in place of the mic, at the same pace; unmuting sends the mic again", async () => {
    const t = setup();
    const ws = await connect(t);
    const loud = new Uint8Array(640).fill(9).buffer;
    const last = () => new Uint8Array(ws.sent.filter((d): d is ArrayBuffer => d instanceof ArrayBuffer).at(-1)!);
    t.session.onMicFrame({ pcm: loud, rms: 0.5, at: 0 });
    expect(last()[0]).toBe(9);
    expect(t.session.level()).toBe(0.5);
    t.session.setMuted(true);
    t.session.onMicFrame({ pcm: loud, rms: 0.5, at: 1 });
    expect(last()).toHaveLength(640);
    expect(last().every((b) => b === 0)).toBe(true);
    expect(t.session.level()).toBe(0);
    expect(t.session.getState().muted).toBe(true);
    t.clock.now += 100;
    t.session.setMuted(false);
    // 20 ms of sound each. Said while muted, and only arriving now: the page was busy.
    t.session.onMicFrame({ pcm: loud, rms: 0.5, at: t.clock.now - 20 });
    expect(last().every((b) => b === 0)).toBe(true);
    for (const saidMuted of [20, 19, 1]) {
      t.session.onMicFrame({ pcm: loud, rms: 0.5, at: t.clock.now + 20 - saidMuted });
      expect(last(), `${saidMuted} ms of it said while muted`).toEqual(new Uint8Array(640));
      expect(t.session.level()).toBe(0);
    }
    t.session.onMicFrame({ pcm: loud, rms: 0.5, at: t.clock.now + 20 });
    expect(last()[0]).toBe(9);
    // Begun before muting, and ended after it.
    t.session.setMuted(true);
    t.session.onMicFrame({ pcm: loud, rms: 0.5, at: t.clock.now + 10 });
    expect(last()).toEqual(new Uint8Array(640));
  });

  describe("a dropped connection", () => {
    it("reconnects by itself: same mic, the old session resumed, the call so far as history, no greeting", async () => {
      const prompt = vi.fn(async () => "be brief");
      const t = setup({ prompt });
      const ws = await connect(t);
      ws.server({ type: "user_turn", turn_id: 2, text: "Remember blue", eager: false });
      ws.server({ type: "agent_text", turn_id: 2, kind: "reply", text: "Blue it is." });
      ws.server({ type: "audio_start", turn_id: 2, kind: "reply" });
      ws.audio(48 * 500);
      ws.server({ type: "agent_done", turn_id: 2 });
      t.clock.now = 700;
      await t.pass(700);
      // Written, never spoken: the person did not hear it, so the call does not remember it.
      ws.server({ type: "agent_text", turn_id: 3, kind: "narration", text: "Nobody heard this." });
      ws.serverClose(1012, "service restart");
      expect(t.session.getState().status).toBe("reconnecting");
      expect(t.audio.onFrame).not.toBeNull(); // the mic was never let go
      await t.pass(300);
      expect(t.sockets).toHaveLength(2);
      const next = t.sockets[1];
      expect(new URL(next.url).searchParams.get("resume")).toBe("s1");
      next.server({ ...SESSION_EVENT, session_id: "s2", resumed: true });
      await flush();
      expect(next.json()[0]).toMatchObject({
        type: "settings",
        greeting: "",
        history: [
          { role: "user", content: "Remember blue" },
          { role: "assistant", content: "Blue it is." },
        ],
      });
      expect(prompt).toHaveBeenLastCalledWith([], "", "");
      next.server({ type: "ready" });
      expect(t.session.getState()).toMatchObject({ status: "live", liveAt: 1_000_000, connectedAt: 1_001_000 });
      expect(t.session.getState().transcript).toHaveLength(3);
      expect(t.turns.map((turn) => turn.text)).not.toContain("Nobody heard this.");
      // The new session numbers its turns from the start again.
      next.server({ type: "user_turn", turn_id: 2, text: "Which colour?", eager: false });
      expect(t.session.getState().transcript.at(-1)).toMatchObject({ role: "user", text: "Which colour?" });
      // The next drop resumes the session it was on.
      next.serverClose(1006);
      await t.pass(300);
      expect(new URL(t.sockets[2].url).searchParams.get("resume")).toBe("s2");
    });

    it("an older server that knows nothing of resuming gets the call so far in the prompt", async () => {
      const prompt = vi.fn(async (said: HistoryLine[]) => said.map((l) => l.content).join("|"));
      const t = setup({ prompt });
      const ws = await connect(t);
      ws.server({ type: "user_turn", turn_id: 2, text: "Remember blue", eager: false });
      ws.serverClose(1006);
      await t.pass(300);
      t.sockets[1].server(SESSION_EVENT);
      await flush();
      const settings = t.sockets[1].json()[0];
      expect(settings.prompt).toBe("Remember blue");
      expect(settings).not.toHaveProperty("history");
    });

    it("keeps trying while the server is away, then says the call dropped, with the turns kept", async () => {
      const t = setup();
      const ws = await connect(t);
      ws.server({ type: "user_turn", turn_id: 2, text: "Hello", eager: false });
      ws.serverClose(1006);
      for (let i = 0; i < 40 && t.session.getState().status === "reconnecting"; i++) {
        await t.pass(4000);
        const s = t.sockets.at(-1)!;
        if (!s.closed && s.readyState === 1) s.serverClose(1006);
      }
      expect(t.sockets.length).toBeGreaterThan(5);
      expect(t.session.getState()).toMatchObject({ status: "ended", lost: true });
      expect(t.session.getState().transcript).toHaveLength(1);
      expect(t.audio.onFrame).toBeNull();
    });

    it("credit running out meanwhile ends the call with that reason; a refusal that may pass is tried again", async () => {
      const t = setup();
      const ws = await connect(t);
      ws.serverClose(1006);
      await t.pass(300);
      t.sockets[1].server({ type: "error", message: "A call is already live.", code: "concurrent_limit" });
      t.sockets[1].serverClose(1008, "concurrent_limit");
      expect(t.session.getState().status).toBe("reconnecting");
      await t.pass(1000);
      t.sockets[2].server({ type: "error", message: "Your credit is used up.", code: "credit_exhausted" });
      expect(t.session.getState()).toMatchObject({ status: "error", errorCode: "credit_exhausted" });
    });

    it("an update asked for meanwhile is spoken once it is back; a tool result of the old session is not sent to the new one", async () => {
      let finish!: (r: { content: string }) => void;
      const t = setup({ run: () => new Promise((resolve) => { finish = resolve; }) });
      const ws = await connect(t);
      ws.server({ type: "tool_call", turn_id: 2, id: "call_1", name: "spawn_status", arguments: "{}" });
      ws.serverClose(1006);
      t.session.narrate("The poem is done.");
      await t.pass(300);
      const next = t.sockets[1];
      next.server({ ...SESSION_EVENT, session_id: "s2", resumed: true });
      await flush();
      next.server({ type: "ready" });
      finish({ content: '{"ok":true}' });
      await flush();
      expect(next.json().filter((m) => m.type === "narrate")).toEqual([{ type: "narrate", text: "The poem is done." }]);
      expect(next.json().some((m) => m.type === "tool_result")).toBe(false);
    });

    it("hanging up while reconnecting ends it", async () => {
      const t = setup();
      const ws = await connect(t);
      ws.serverClose(1006);
      t.session.stop();
      await t.pass(10_000);
      expect(t.sockets).toHaveLength(1);
      expect(t.session.getState()).toMatchObject({ status: "ended", lost: false });
    });
  });

  it("a first connection that never answers fails instead of dialing for ever", async () => {
    const t = setup();
    await t.session.start();
    await t.pass(16_000);
    expect(t.session.getState()).toMatchObject({ status: "error", error: expect.stringContaining("could not be reached") });
  });

  it("bounds the history it sends, keeping the newest", () => {
    const lines = Array.from({ length: 100 }, (_, i): HistoryLine => ({ role: "user", content: `line ${i}` }));
    expect(boundedHistory(lines)).toHaveLength(60);
    expect(boundedHistory(lines).at(-1)?.content).toBe("line 99");
    expect(boundedHistory([{ role: "user", content: "x".repeat(20_000) }, { role: "user", content: "y".repeat(10_000) }])).toHaveLength(1);
    expect(resumeSessionUrl("wss://a.example/v1/voice/session", null)).toBe("wss://a.example/v1/voice/session");
  });
});
