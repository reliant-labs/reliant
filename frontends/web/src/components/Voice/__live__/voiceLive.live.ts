// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * DEV-ONLY live E2E of voice calls against a RUNNING control-plane dev
 * stack (scripts/voice-e2e.sh runs it with the right env under
 * vitest.voice-live.config.ts; the unit suite never includes *.live.ts). Nothing here is faked except the microphone and
 * the speaker: the app's own VoiceSession, call tools and voice chat run
 * against the real /v1/voice/session socket and the real reliant
 * API, and the "user" is speech synthesized by Deepgram TTS through LiteLLM.
 *
 * It proves, in one call:
 *   1. the transcript of a spoken question;
 *   2. a streamed think (the server's latency event: llm_streamed) whose TTS
 *      audio comes back before the LLM finishes;
 *   3. per-turn latency, end of the user's speech → first agent audio byte,
 *      measured here on the client's own clock;
 *   4. a barge-in: speaking over a long answer cuts it (barge_in, turn_cut);
 *   5. one `spawn` call that starts a real sub-agent through the call's
 *      voice chat, then the spoken completion update (a narration);
 *   6. a typed line: answered aloud, as a turn like a spoken one;
 *   7. "tell that chat to …": the voice looks the chat up, asks ONE question
 *      that holds none of the words a person answers with, and sends the
 *      message only once the person says yes;
 *   8. the call's spoken turns saved into the voice chat as TRANSCRIPT rows
<<<<<<< HEAD
 *      (AppendVoiceTranscript), read back with ListMessages;
 *   9. a second call, in an ordinary chat: work asked for aloud is exactly one
 *      message to that chat's own agent, whose end is spoken.
=======
 *      (AppendVoiceTranscript), read back with ListMessages.
>>>>>>> refs/remotes/origin/main
 *
 * The app reads the voice chat's update stream to know when to look for
 * news; this harness polls instead (no browser stream transport in node).
 */

import { writeFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import type { AudioIO, MicFrame } from "../audio";
<<<<<<< HEAD
import { ChatActivity, DisplayStyle, MessageRole } from "../../../gen/reliant/v1/chat_pb";
import { createVoiceChat } from "../voiceChat";
import { TranscriptWriter, chatTranscriptSink } from "../transcriptWriter";
import { readChatAudience } from "../chatAudience";
import { HAND_OFF_PREFIX } from "../handOff";
=======
import { DisplayStyle, MessageRole } from "../../../gen/reliant/v1/chat_pb";
import { createVoiceChat } from "../voiceChat";
import { TranscriptWriter, chatTranscriptSink } from "../transcriptWriter";
import { readChatAudience } from "../chatAudience";
>>>>>>> refs/remotes/origin/main
import { liveClients } from "./liveClients";
import { frontAgentPrompt } from "../frontAgentPrompt";
import { INPUT_SAMPLE_RATE, OUTPUT_SAMPLE_RATE, bearerProtocols, type ServerEvent } from "../voiceProtocol";
import { createVoiceTools } from "../voiceTools";
import { VoiceSession, type SocketLike } from "../voiceSession";

const env = process.env;
const live = env.VOICE_E2E === "1";

const FRAME_MS = 20;
const FRAME_BYTES = (INPUT_SAMPLE_RATE * FRAME_MS * 2) / 1000; // linear16 mono

/** Node's built-in WebSocket (undici), which takes headers (LiteLLM authenticates by bearer header). */
const NodeWS = globalThis.WebSocket as unknown as new (url: string, init: { protocols?: string[]; headers?: Record<string, string> }) => WebSocket;

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));
const now = () => performance.now();

/** Deepgram TTS through LiteLLM's /deepgram/v1/speak: `text` as 16 kHz linear16 (the mic's format). */
async function synthesize(text: string): Promise<Buffer> {
  const u = new URL("/deepgram/v1/speak", env.VOICE_E2E_LITELLM_URL);
  u.protocol = u.protocol === "https:" ? "wss:" : "ws:";
  u.search = new URLSearchParams({ model: "aura-2-thalia-en", encoding: "linear16", sample_rate: String(INPUT_SAMPLE_RATE), mip_opt_out: "true" }).toString();
  const ws = new NodeWS(u.toString(), { headers: { Authorization: `Bearer ${env.VOICE_E2E_LITELLM_KEY}` } });
  ws.binaryType = "arraybuffer";
  const chunks: Buffer[] = [];
  await new Promise<void>((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`TTS synthesis of "${text}" timed out`)), 30_000);
    ws.onopen = () => {
      ws.send(JSON.stringify({ type: "Speak", text }));
      ws.send(JSON.stringify({ type: "Flush" }));
    };
    ws.onmessage = (ev: MessageEvent) => {
      if (ev.data instanceof ArrayBuffer) {
        chunks.push(Buffer.from(ev.data));
        return;
      }
      const msg = JSON.parse(String(ev.data)) as { type?: string };
      if (msg.type === "Flushed") {
        clearTimeout(timer);
        ws.send(JSON.stringify({ type: "Close" }));
        resolve();
      }
    };
    ws.onerror = () => reject(new Error("LiteLLM /deepgram/v1/speak refused the socket (no DEEPGRAM_API_KEY on LiteLLM, or the key/model is not allowed)"));
  });
  ws.close();
  const pcm = Buffer.concat(chunks);
  if (pcm.length < INPUT_SAMPLE_RATE) throw new Error(`TTS returned ${pcm.length} bytes for "${text}"`);
  return pcm;
}

/** Trailing silence of a 16 kHz linear16 clip, in ms (|sample| under ~1% of full scale). */
function trailingSilenceMs(pcm: Buffer): number {
  let i = pcm.length - 2;
  while (i >= 0 && Math.abs(pcm.readInt16LE(i)) < 330) i -= 2;
  return ((pcm.length - 2 - i) / 2 / INPUT_SAMPLE_RATE) * 1000;
}

/**
 * A microphone that streams in real time, as getUserMedia does: silence
 * always, speech when said; and a speaker that records when agent audio
 * arrives and "plays" it on a simulated clock.
 */
class LiveAudio implements AudioIO {
  private onFrame: ((f: MicFrame) => void) | null = null;
  private queue: Buffer[] = [];
  private running = false;
  private playEnd = 0;
  /** Client time the last frame of the most recent utterance was sent. */
  speechEndAt = 0;
  played: { at: number; bytes: number }[] = [];

  async startCapture(onFrame: (frame: MicFrame) => void): Promise<void> {
    this.onFrame = onFrame;
    this.running = true;
    void this.pump();
  }

  private async pump(): Promise<void> {
    const silence = Buffer.alloc(FRAME_BYTES);
    let next = now();
    while (this.running) {
      const speech = this.queue.shift();
      const frame = speech ?? silence;
      const pcm = frame.buffer.slice(frame.byteOffset, frame.byteOffset + frame.byteLength) as ArrayBuffer;
      this.onFrame?.({ pcm, rms: speech ? 0.1 : 0, at: now() });
      if (speech && this.queue.length === 0) this.speechEndAt = now();
      next += FRAME_MS;
      await sleep(Math.max(0, next - now()));
    }
  }

  /** Say pcm (16 kHz linear16) into the mic; resolves when the last frame is sent. */
  async say(pcm: Buffer): Promise<number> {
    for (let i = 0; i < pcm.length; i += FRAME_BYTES) {
      const f = Buffer.alloc(FRAME_BYTES);
      pcm.copy(f, 0, i, Math.min(i + FRAME_BYTES, pcm.length));
      this.queue.push(f);
    }
    while (this.queue.length > 0) await sleep(5);
    return this.speechEndAt;
  }

  stopCapture(): void {
    this.running = false;
  }
  play(pcm: ArrayBuffer): number {
    const t = now();
    this.played.push({ at: t, bytes: pcm.byteLength });
    const start = Math.max(t, this.playEnd);
    this.playEnd = start + this.chunkMs(pcm);
    return start;
  }
  chunkMs(pcm: ArrayBuffer): number {
    return (pcm.byteLength / 2 / OUTPUT_SAMPLE_RATE) * 1000;
  }
  playingUntil(): number {
    return this.playEnd;
  }
  interrupt(): void {
    this.playEnd = now();
  }
  close(): void {
    this.running = false;
  }
}

type Timed = { at: number; ev: ServerEvent } | { at: number; audio: number };

describe.skipIf(!live)("voice calls, live against the dev stack", () => {
  it("transcribes, streams, speaks early, barges in and spawns a real sub-agent", { timeout: 28 * 60_000 }, async () => {
    const clients = liveClients();

    const log: Timed[] = [];
    const events = () => log.filter((l): l is { at: number; ev: ServerEvent } => "ev" in l).map((l) => l);
    async function waitFor<T extends ServerEvent>(what: string, pred: (ev: ServerEvent) => ev is T, timeoutMs: number, after = 0): Promise<{ at: number; ev: T }> {
      const deadline = now() + timeoutMs;
      for (;;) {
        const hit = events().find((l) => l.at >= after && pred(l.ev));
        if (hit) return hit as { at: number; ev: T };
        if (now() > deadline) throw new Error(`timed out waiting for ${what}; last events: ${JSON.stringify(events().slice(-8).map((l) => l.ev))}`);
        await sleep(20);
      }
    }
    const firstAudioAfter = async (after: number, timeoutMs: number) => {
      const deadline = now() + timeoutMs;
      for (;;) {
        const hit = log.find((l) => "audio" in l && l.at >= after);
        if (hit) return hit.at;
        if (now() > deadline) throw new Error("timed out waiting for agent audio");
        await sleep(5);
      }
    };

    let settingsSent = "";
    /** What the agent said in a turn. */
    const textOf = (turnId: number) =>
      events()
        .filter((l) => l.ev.type === "agent_text" && (l.ev as { turn_id: number }).turn_id === turnId)
        .map((l) => (l.ev as { text: string }).text)
        .join("");
    const news: { at: number; text: string }[] = [];
    let session: VoiceSession | null = null;
    const voiceChat = createVoiceChat(clients, {
      thinkTag: "fast",
      resultTimeoutMs: 18_000,
      onNews: (text) => {
        news.push({ at: now(), text });
        session?.narrate(text);
      },
    });
    const poller = setInterval(() => void voiceChat.poll().catch(() => undefined), 3000);
    const projects = (await clients.projects.listProjects({ limit: 100 })).projects;
    expect(projects.length, "the test user needs a project for the voice chat").toBeGreaterThan(0);
    const project = [...projects].sort((a, b) => (b.lastActive || "").localeCompare(a.lastActive || ""))[0];
    const writer = new TranscriptWriter(chatTranscriptSink(clients.chat));

    const audio = new LiveAudio();
    const createSocket = (url: string, protocols: string[]): SocketLike => {
      const ws = new NodeWS(url, { protocols });
      ws.binaryType = "arraybuffer";
      const sock = {
        get binaryType() {
          return ws.binaryType;
        },
        set binaryType(_v: string) {
          ws.binaryType = "arraybuffer";
        },
        get readyState() {
          return ws.readyState;
        },
        send: (d: string | ArrayBuffer) => {
          if (typeof d === "string" && d.startsWith('{"type":"settings"')) settingsSent = d;
          ws.send(d);
        },
        close: (code?: number, reason?: string) => ws.close(code, reason),
        onopen: null as SocketLike["onopen"],
        onmessage: null as SocketLike["onmessage"],
        onclose: null as SocketLike["onclose"],
        onerror: null as SocketLike["onerror"],
      };
      ws.onopen = () => sock.onopen?.({});
      ws.onmessage = (ev: MessageEvent) => {
        // The page's socket, observed: every server event and audio chunk, timestamped.
        if (ev.data instanceof ArrayBuffer) log.push({ at: now(), audio: ev.data.byteLength });
        else log.push({ at: now(), ev: JSON.parse(String(ev.data)) as ServerEvent });
        sock.onmessage?.({ data: ev.data });
      };
      ws.onclose = (ev: CloseEvent) => sock.onclose?.({ code: ev.code, reason: ev.reason });
      ws.onerror = (err) => {
        log.push({ at: now(), ev: { type: "error", message: "socket error (handshake refused?)" } });
        sock.onerror?.(err);
      };
      return sock;
    };

    session = new VoiceSession({
      url: env.VOICE_E2E_WS_URL!,
      // As the page does: the session token as the ["bearer", <token>] subprotocols.
      protocols: async () => bearerProtocols(env.VOICE_E2E_TOKEN ?? null),
      createSocket,
      audio,
      tools: createVoiceTools(voiceChat, { projectId: project.id, light: clients.light, clients: clients.tools, shared: async () => (await readChatAudience(clients, await voiceChat.ready())) !== null, beforeSend: () => writer.flush() }),
      prompt: async (_said, instructions) => frontAgentPrompt({ project: project.name, now: new Date().toString(), instructions }),
      onMicReady: () => {
        void voiceChat.start(project.id).then((id) => writer.setChat(id));
      },
      onTurn: (turn) => writer.add(turn),
    });

    const utterances = {
      question: "What is the capital of France?",
      question2: "And what is the capital of Japan?",
      // A reply of several clauses the front agent gives itself (its prompt
      // refuses long stories and would delegate them): what it can do for me.
      long: "Hi there. Tell me, in a couple of sentences, what kinds of things you can do for me?",
      stop: "Stop, stop. Wait a second.",
      tell: "Tell the zebra migration chat to add a rollback step.",
      yes: "Yes, please do.",
<<<<<<< HEAD
      work: "Please get the test suite of this project run, and tell me when that is done.",
=======
>>>>>>> refs/remotes/origin/main
      spawn: "Please start a general sub-agent to write a two line poem about the ocean, and tell me when it is done.",
    };
    const pcm = Object.fromEntries(await Promise.all(Object.entries(utterances).map(async ([k, t]) => [k, await synthesize(t)] as const))) as Record<keyof typeof utterances, Buffer>;

    const report: Record<string, unknown> = { project: project.name, utterances };
    try {
      await session.start();
      await waitFor("ready", (e): e is ServerEvent => e.type === "ready", 20_000);

      // ── 1–3: short questions; transcript, streamed think, per-turn latency ──
      // A one-sentence answer is generated before its first clause is
      // synthesized, so TTS-before-LLM-end is checked on the long story below.
      const ask = async (key: "question" | "question2", mustHear: string[], mustSay: string) => {
        const start = now();
        // End of SPEECH, not of the clip: Aura's audio ends in silence.
        const speechEnd = (await audio.say(pcm[key])) - trailingSilenceMs(pcm[key]);
        const turn = await waitFor(`${key}'s user_turn`, (e): e is Extract<ServerEvent, { type: "user_turn" }> => e.type === "user_turn" && mustHear.every((w) => e.text.toLowerCase().includes(w)), 20_000, start);
        for (const w of mustHear) expect(turn.ev.text.toLowerCase()).toContain(w);
        const audioStart = await waitFor(`${key}'s audio_start`, (e): e is Extract<ServerEvent, { type: "audio_start" }> => e.type === "audio_start" && e.turn_id === turn.ev.turn_id, 20_000, start);
        const firstAudio = await firstAudioAfter(audioStart.at, 10_000);
        const latency = await waitFor(`${key}'s latency`, (e): e is Extract<ServerEvent, { type: "latency" }> => e.type === "latency" && e.turn_id === turn.ev.turn_id, 30_000, start);
        expect(latency.ev.llm_streamed, "think must be a streamed request").toBe(true);
        const answer = events()
          .filter((l) => l.ev.type === "agent_text" && (l.ev as { turn_id: number }).turn_id === turn.ev.turn_id)
          .map((l) => (l.ev as { text: string }).text)
          .join("");
        expect(answer.toLowerCase()).toContain(mustSay);
        await sleep(4000);
        return {
          transcript: turn.ev.text,
          answer,
          eager: turn.ev.eager,
          // The headline number: the user stops talking → the first agent audio byte arrives here.
          client_speech_end_to_first_audio_ms: Math.round(firstAudio - speechEnd),
          // Its STT share: end of speech → the server's end-of-turn event here.
          client_speech_end_to_eot_ms: Math.round(turn.at - speechEnd),
          server: latency.ev,
        };
      };
      report.question = await ask("question", ["capital", "france"], "paris");
      report.question2 = await ask("question2", ["japan"], "tokyo");

      // ── 4: barge-in over a long answer ──
      const lStart = now();
      await audio.say(pcm.long);
      const lTurn = await waitFor("the long request's user_turn", (e): e is Extract<ServerEvent, { type: "user_turn" }> => e.type === "user_turn" && /can do/i.test(e.text), 20_000, lStart);
      const lAudio = await waitFor("the story's audio_start", (e): e is Extract<ServerEvent, { type: "audio_start" }> => e.type === "audio_start" && e.turn_id === lTurn.ev.turn_id, 20_000, lStart);
      await firstAudioAfter(lAudio.at, 10_000);
      // A multi-clause reply: its first audio must come back while the model is still writing.
      const lLatency = await waitFor("the story's latency", (e): e is Extract<ServerEvent, { type: "latency" }> => e.type === "latency" && e.turn_id === lTurn.ev.turn_id, 30_000, lStart);
      expect(lLatency.ev.llm_streamed, "think must be a streamed request").toBe(true);
      expect(lLatency.ev.tts_first_audio_before_llm_end, "the story's first TTS audio must arrive before the LLM finishes").toBe(true);
      report.story = { server: lLatency.ev };
      await sleep(400); // the agent is mid-reply
      const sStart = now();
      await audio.say(pcm.stop);
      const barge = await waitFor("barge_in", (e): e is Extract<ServerEvent, { type: "barge_in" }> => e.type === "barge_in" && e.turn_id === lTurn.ev.turn_id, 15_000, sStart);
      const cut = await waitFor("turn_cut", (e): e is Extract<ServerEvent, { type: "turn_cut" }> => e.type === "turn_cut" && e.turn_id === lTurn.ev.turn_id, 15_000, sStart);
      expect(cut.ev.played_ms).toBeGreaterThan(0);
      expect(cut.ev.heard.length).toBeLessThan(cut.ev.generated.length);
      report.barge_in = { after_stop_started_ms: Math.round(barge.at - sStart), played_ms: cut.ev.played_ms, heard: cut.ev.heard, generated_chars: cut.ev.generated.length };
      await sleep(6000);

      // ── 5: spawn a real sub-agent; its completion is spoken ──
      const pStart = now();
      await audio.say(pcm.spawn);
      const call = await waitFor("a spawn tool call", (e): e is Extract<ServerEvent, { type: "tool_call" }> => e.type === "tool_call" && e.name === "spawn", 30_000, pStart);
      const tool = await (async () => {
        const deadline = now() + 60_000;
        for (;;) {
          const t = session!.getState().tools.find((x) => x.id === call.ev.id && x.status !== "running");
          if (t) return t;
          if (now() > deadline) throw new Error("the spawn call never returned");
          await sleep(100);
        }
      })();
      expect(tool.status, `spawn result: ${tool.result}`).toBe("ok");
      const spawnCalls = events().filter((l) => l.at >= pStart && l.ev.type === "tool_call" && (l.ev as { name: string }).name === "spawn");
      expect(spawnCalls.length).toBe(1);
      const done = await (async () => {
        const deadline = now() + 10 * 60_000;
        for (;;) {
          const n = news.find((x) => x.at >= pStart && / finished/.test(x.text));
          if (n) return n;
          if (now() > deadline) throw new Error(`no completion update; news so far: ${JSON.stringify(news)}`);
          await sleep(500);
        }
      })();
      const narration = await waitFor("the spoken completion update", (e): e is Extract<ServerEvent, { type: "audio_start" }> => e.type === "audio_start" && e.kind === "narration", 60_000, done.at);
      await firstAudioAfter(narration.at, 10_000);
      report.spawn = { arguments: call.ev.arguments, result: tool.result, ms: tool.ms, voice_chat: voiceChat.chatId(), completion_update: done.text, update_spoken_after_ms: Math.round(narration.at - done.at) };

      // ── 6: a typed line ──
      const offered = new Set((JSON.parse(settingsSent) as { tools: Array<{ name: string }> }).tools.map((t) => t.name));
      report.tools_offered = [...offered];
      const tStart = now();
      if (session.typeText("What is the capital of Italy? Answer in one word.")) {
        const typed = await waitFor("the typed line's user_turn", (e): e is Extract<ServerEvent, { type: "user_turn" }> => e.type === "user_turn" && e.typed === true, 20_000, tStart);
        const spoken = await waitFor("its spoken answer", (e): e is Extract<ServerEvent, { type: "audio_start" }> => e.type === "audio_start" && e.turn_id === typed.ev.turn_id, 20_000, tStart);
        await firstAudioAfter(spoken.at, 10_000);
        await sleep(4000);
        expect(textOf(typed.ev.turn_id).toLowerCase()).toContain("rome");
        report.typed = { answer: textOf(typed.ev.turn_id), ms_to_first_audio: Math.round(spoken.at - tStart) };
      } else report.typed = "this voice server takes no typed lines";

      // ── 7: look up, one question, "yes", act ──
      if (offered.has("send_to_chat")) {
        const target = await clients.chat.startChat({ projectId: project.id, title: "Zebra migration", messages: [{ role: MessageRole.USER, content: "Reply with the single word: ready." }] });
        const targetId = target.chat!.id;
        const isSend = (e: ServerEvent): e is Extract<ServerEvent, { type: "tool_call" }> => e.type === "tool_call" && e.name === "send_to_chat";
        const aStart = now();
        await audio.say(pcm.tell);
        await waitFor("a find_chats call", (e): e is Extract<ServerEvent, { type: "tool_call" }> => e.type === "tool_call" && e.name === "find_chats", 30_000, aStart);
        await sleep(12_000); // the follow-up, spoken to its end
        expect(events().some((l) => l.at >= aStart && isSend(l.ev)), "nothing is sent before the person agrees").toBe(false);
        const question = events().filter((l) => l.at >= aStart && l.ev.type === "agent_text").map((l) => (l.ev as { text: string }).text).join("");
        report.confirming_question = question;
        expect(question).toContain("?");
        // The voice server takes a short answer made of words just spoken for an echo.
        expect(question).not.toMatch(/\b(yes|no|right|okay|ok|correct)\b/i);
        const yStart = now();
        await audio.say(pcm.yes);
        const sent = await waitFor("send_to_chat once the person agreed", isSend, 30_000, yStart);
        expect((JSON.parse(sent.ev.arguments) as { chat_id: string }).chat_id).toBe(targetId);
        const arrived = async () => (await clients.chat.listMessages({ chatId: targetId, threadId: targetId, recent: 50 })).messages.some((m) => m.role === MessageRole.USER && /rollback/i.test(m.contentBlocks.map((b) => b.content ?? "").join(" ")));
        const until = now() + 30_000;
        while (!(await arrived()) && now() < until) await sleep(1000);
        const sending = () => session!.getState().tools.find((t) => t.name === "send_to_chat");
        while (sending()?.status === "running" && now() < until) await sleep(100);
        report.sent_to_chat = { arguments: sent.ev.arguments, result: sending()?.result, arrived: await arrived() };
        // A chat whose agent is busy gets it at its next step: the tool's own answer says which.
        expect(sending()?.status, sending()?.result).toBe("ok");
        // "Not confirmed" is no error either: then only the message itself shows it got there.
        if ((JSON.parse(sending()!.result!) as { pending?: boolean }).pending) expect(await arrived(), "the message arrived").toBe(true);
        await sleep(4000);
      } else report.confirming_question = "this server lists no light tools";

      // ── 8: the spoken turns are in the voice chat, as transcript rows ──
      session.stop();
      await writer.flush();
      const chatId = voiceChat.chatId()!;
      const saved = (await clients.chat.listMessages({ chatId, threadId: chatId, recent: 200 })).messages.filter((m) => m.displayStyle === DisplayStyle.TRANSCRIPT);
      const savedText = saved.map((m) => m.contentBlocks.map((b) => b.content ?? "").join(" ")).join("\n").toLowerCase();
      expect(savedText).toContain("capital of france");
      expect(savedText).toContain("paris");
      report.transcript_rows = saved.length;

      // ── 9: a call in an ordinary chat hands the work to the chat's own agent ──
      const ordinary = await clients.chat.startChat({ projectId: project.id, title: "Ordinary chat for a call", messages: [{ role: MessageRole.USER, content: "Reply with the single word: ready." }] });
      const ordinaryId = ordinary.chat!.id;
      const ordinaryNews: { at: number; text: string }[] = [];
      const writer2 = new TranscriptWriter(chatTranscriptSink(clients.chat));
      let session2: VoiceSession | null = null;
      const joined = createVoiceChat(clients, {
        thinkTag: "fast",
        beforeSend: () => writer2.flush(),
        onNews: (text) => {
          ordinaryNews.push({ at: now(), text });
          session2?.narrate(text);
        },
      });
      const readyBy = now() + 120_000;
      while ((await clients.chat.getChat({ chatId: ordinaryId })).chat?.activity !== ChatActivity.IDLE && now() < readyBy) await sleep(1000);
      const audio2 = new LiveAudio();
      session2 = new VoiceSession({
        url: env.VOICE_E2E_WS_URL!,
        protocols: async () => bearerProtocols(env.VOICE_E2E_TOKEN ?? null),
        createSocket,
        audio: audio2,
        tools: createVoiceTools(joined, { projectId: project.id, ordinary: true, light: clients.light, clients: clients.tools, shared: async () => (await readChatAudience(clients, ordinaryId)) !== null, beforeSend: () => writer2.flush() }),
        prompt: async (_said, instructions) => frontAgentPrompt({ project: project.name, now: new Date().toString(), instructions, chat: { id: ordinaryId, view: await joined.view() } }),
        onMicReady: () => {
          void joined.join(ordinaryId).then((id) => writer2.setChat(id));
        },
        onTurn: (turn) => writer2.add(turn),
      });
      const poller2 = setInterval(() => void joined.poll().catch(() => undefined), 3000);
      try {
        const oStart = now();
        await session2.start();
        await waitFor("the second call's ready", (e): e is ServerEvent => e.type === "ready", 20_000, oStart);
        const wStart = now();
        await audio2.say(pcm.work);
        const handed = await waitFor("a spawn call for the work", (e): e is Extract<ServerEvent, { type: "tool_call" }> => e.type === "tool_call" && e.name === "spawn", 30_000, wStart);
        const endBy = now() + 10 * 60_000;
        while (!ordinaryNews.some((n) => n.at >= handed.at && /^The chat's agent (finished|failed)/.test(n.text))) {
          if (now() > endBy) throw new Error(`the run's end was never told; news: ${JSON.stringify(ordinaryNews)}`);
          await sleep(500);
        }
        const ended = ordinaryNews.find((n) => n.at >= handed.at && /^The chat's agent/.test(n.text))!;
        expect(ended.text).toMatch(/^The chat's agent finished/);
        const told = await waitFor("the run's end, spoken", (e): e is Extract<ServerEvent, { type: "audio_start" }> => e.type === "audio_start" && e.kind === "narration", 60_000, ended.at);
        const rows = (await clients.chat.listMessages({ chatId: ordinaryId, threadId: ordinaryId, recent: 200 })).messages;
        const asked = rows.filter((m) => m.role === MessageRole.USER && m.contentBlocks.some((b) => b.content?.startsWith(HAND_OFF_PREFIX)));
        expect(asked).toHaveLength(1);
        expect(rows.filter((m) => m.role === MessageRole.USER && m.displayStyle === undefined && !m.sender)).toHaveLength(2); // the chat's first message, and this
        report.ordinary_chat = { chat: ordinaryId, message: asked[0].contentBlocks[0].content, update: ended.text, handed_to_end_ms: Math.round(ended.at - handed.at), update_spoken_after_ms: Math.round(told.at - ended.at) };
      } finally {
        clearInterval(poller2);
        joined.close();
        session2.stop();
        await writer2.flush().catch(() => undefined);
      }
    } finally {
      clearInterval(poller);
      voiceChat.close();
      session.stop();
      await writer.flush().catch(() => undefined);
      report.turns = session.getState().turns;
      report.events = events().map((l) => ({ t: Math.round(l.at), ...l.ev }));
      if (env.VOICE_E2E_REPORT) writeFileSync(env.VOICE_E2E_REPORT, JSON.stringify(report, null, 2));
    }
  });
});
