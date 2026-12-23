// Copyright (c) 2026 Reliant Labs

/**
 * The app's one voice call: its session, its voice chat, the transcript
 * writes and the voice chat's update stream, behind a small store the call
 * UI reads (ComposerCallBar, AwayCallBar, VoiceMicButton). What is said shows
 * in the chat's own timeline (liveTranscript.ts).
 *
 * A call:
 *   1. opens the mic (VoiceSession.start); a refused permission stops here,
 *      before anything is created;
 *   2. creates its voice chat in the project (or continues the voice chat
 *      it was started from) and, once the chat exists, watches its update
 *      stream: each event runs the voice chat's poll (debounced), which turns
 *      sub-agent reports, questions and approvals into spoken updates;
 *   3. saves every finished spoken turn into the chat with
 *      AppendVoiceTranscript (TranscriptWriter), flushed when the call ends,
 *      whoever ended it;
 *   4. comes back by itself when its connection drops (VoiceSession), in the
 *      same chat, with the turns so far in the new session's prompt.
 *
 * Everything outside the browser tab is a dependency (VoiceCallDeps), set by
 * voiceCallRuntime.ts in the app and by tests with configureVoiceCall.
 */

import { create } from "zustand";
import type { AudioIO } from "./audio";
import type { ChatAudience } from "./chatAudience";
import { frontAgentPrompt } from "./frontAgentPrompt";
import { publishLiveTranscript } from "./liveTranscript";
import { TranscriptWriter, type TranscriptSink } from "./transcriptWriter";
import { createVoiceChat, voiceChatTitle, type VoiceChat, type VoiceChatClients } from "./voiceChat";
import { VoiceSession, initialVoiceState, type SocketFactory, type VoiceState } from "./voiceSession";
import { createVoiceTools } from "./voiceTools";
import type { ClientToolClients } from "./clientTools";
import type { LightToolClient } from "./lightTools";
import { onBeforeChatSend } from "../../lib/beforeChatSend";
import { toast } from "../../lib/toast-manager";
import { HAND_OFF_PREFIX } from "./handOff";
import { clip } from "./untrusted";

export interface VoiceCallDeps {
  /** The voice session's ws(s) URL; null when this app has no control plane. */
  sessionUrl(): string | null;
  protocols(): Promise<string[]>;
  createSocket: SocketFactory;
  createAudio(): AudioIO;
  clients: VoiceChatClients;
  /** The server's light tools, and the clients of the ones the app serves itself. */
  light?: LightToolClient;
  toolClients?: ClientToolClients;
  transcriptSink: TranscriptSink;
  /** Who else can read a chat, asked of the server now. */
  audience(chatId: string): Promise<ChatAudience>;
  /** Watches a chat's update stream: onActivity on every event. Returns the stop. */
  watchChat(chatId: string, onActivity: () => void): () => void;
  /** The organization the app acts in now; null while it is not known. */
  orgId?(): string | null;
  /** The model tag the voice chat's delegate runs on. */
  thinkTag: string;
  /** Calls back when a live connection may have died unnoticed (the network came back, the page was frozen). Returns the stop. */
  onConnectionDoubt?(cb: () => void): () => void;
  /** The page on screen, to come back to. */
  page?(): string;
  /**
   * Puts away the chat a call made (`title` is the name it gave it) if nothing
   * is in it, and takes a person looking at it back to `from`. Whether it did
   * (emptyChat.ts). `inCall`: whether another call is in it by now.
   */
  putAwayIfEmpty?(chat: { id: string; title: string; from: string | null; inCall: () => boolean }): Promise<boolean>;
  /** Keeps the screen on for the call (a phone that sleeps drops it). Returns the release. */
  keepAwake?(): () => void;
  /** Overrides for tests. */
  now?: () => number;
  wallNow?: () => number;
  debounceMs?: number;
}

export interface StartCallOptions {
  projectId: string;
  projectName: string;
  /** Hold the call in this chat instead of creating one. */
  continueChatId?: string | null;
  /** That chat is an ordinary one of the person's, not a voice chat (isVoiceChat). */
  ordinary?: boolean;
  /** The chat whose composer started the call; none for a new chat's. */
  originChatId?: string | null;
}

export type CallPhase = "idle" | "starting" | "live" | "reconnecting" | "ended" | "error";

/** A call is on (or on its way): it can be hung up. */
export function callActive(phase: CallPhase): boolean {
  return phase === "starting" || phase === "live" || phase === "reconnecting";
}

export interface VoiceCallState {
  phase: CallPhase;
  voice: VoiceState;
  projectId: string | null;
  projectName: string | null;
  /** The call's voice chat, once it exists. */
  chatId: string | null;
  /** The call is in one of the person's ordinary chats, whose own agent does the work. */
  ordinary: boolean;
  /** Who else can read the call's chat. Once shared it counts as shared for the rest of the call. */
  audience: ChatAudience;
  /** The voice chat could not be created or read. */
  chatError: string | null;
  /** Transcript turns could not be saved (the last error). */
  saveError: string | null;
  /** The transcript is being written after the call ended. */
  saving: boolean;
  /** The chat whose composer started the call: it shows the call until the call's own chat is open. */
  originChatId: string | null;
  /** The call's chat has been on screen, or the person went elsewhere first: the origin composer is done with the call, and nothing opens the chat by itself. */
  arrived: boolean;
  start(opts: StartCallOptions): Promise<void>;
  /** Hang up; resolves once the transcript is saved. */
  hangUp(): Promise<void>;
  /** Retry saving retained turns without starting another call. */
  retrySave(): Promise<void>;
  /** Start the last call again (a retryable failure). */
  retry(): Promise<void>;
  /** Clear an ended or failed call. */
  dismiss(): void;
  setMuted(muted: boolean): void;
  setArrived(): void;
}

/** At most this often the stream's events ask again who reads the chat; a lookup that depends on it asks every time. */
const AUDIENCE_EVERY_MS = 5_000;

/** How long "Call ended" stays when there is nothing to act on. */
const ENDED_NOTICE_MS = 6000;

let configured: VoiceCallDeps | null = null;
let resolveDefault: (() => VoiceCallDeps) | null = null;

/** Sets the call's dependencies (tests; the app registers its runtime lazily). */
export function configureVoiceCall(deps: VoiceCallDeps | null): void {
  configured = deps;
}

/** The app's runtime registers itself here (voiceCallRuntime.ts). */
export function registerVoiceCallRuntime(factory: () => VoiceCallDeps): void {
  resolveDefault = factory;
}

function deps(): VoiceCallDeps {
  if (!configured && resolveDefault) configured = resolveDefault();
  if (!configured) throw new Error("voice calls are not configured");
  return configured;
}

/** Whether this app can place a call at all (it has a control plane). */
export function voiceAvailable(): boolean {
  try {
    return deps().sessionUrl() !== null;
  } catch {
    return false;
  }
}

/** Who else can read `chatId`, before a call starts in it. */
export function chatAudience(chatId: string): Promise<ChatAudience> {
  return deps().audience(chatId);
}

function phaseOf(status: VoiceState["status"]): CallPhase {
  return status === "connecting" ? "starting" : status;
}

/** "Tuesday 22 December 2026, 14:05, Europe/London": what "today at three" means to the person. */
const spokenNow = (at = new Date()) =>
  `${at.toLocaleString("en-GB", { weekday: "long", day: "numeric", month: "long", year: "numeric", hour: "2-digit", minute: "2-digit" })}, ${Intl.DateTimeFormat().resolvedOptions().timeZone}`;

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

interface Call {
  session: VoiceSession;
  audio: AudioIO;
  /** The audio's clock (performance.now()-like). */
  now: () => number;
  voiceChat: VoiceChat;
  writer: TranscriptWriter;
  chatReady: Promise<string> | null;
  unwatch: (() => void) | null;
  /** Undoes what the call holds on the page (listeners, the screen lock). */
  release: Array<() => void>;
  finishing: Promise<void> | null;
  /** Putting its empty chat away (tidy), once it has ended. */
  tidying: Promise<void> | null;
  /** The name the call gave the chat it made. */
  title: string;
  /** The page it was started from. */
  from: string | null;
  /** The person began to say something, finished or not. */
  spoke: boolean;
  opts: StartCallOptions;
}

let current: Call | null = null;
/** The empty chats being put away now, and whether each was. */
const puttingAway = new Map<string, Promise<boolean>>();

/**
 * Puts chat `id` away with `put`, after a call or for a page that closed too
 * soon. Whether it is gone. Archiving stops what runs in a chat, so a call
 * started in it meanwhile waits for this (start).
 */
export async function whilePuttingAway(id: string, put: () => Promise<boolean>): Promise<boolean> {
  const putting = put().catch(() => false);
  puttingAway.set(id, putting);
  try {
    return await putting;
  } finally {
    if (puttingAway.get(id) === putting) puttingAway.delete(id);
  }
}

/** How loud the call is right now, 0..1 (the level meter reads it every frame). */
export function callLevel(): number {
  return current?.session.level() ?? 0;
}

/** Saves what has been said so far in `chatId`'s call, so a message sent next comes after it. */
export async function flushCallTranscript(chatId: string | null | undefined): Promise<void> {
  if (chatId && current && useVoiceCallStore.getState().chatId === chatId) await current.writer.flush();
}

onBeforeChatSend(flushCallTranscript);

/**
 * Says a typed line to the voice agent of `chatId`'s call. False when there is
 * no such call, or it cannot take the line: it goes to the chat's own agent.
 */
export function typeOnCall(chatId: string | null | undefined, text: string): boolean {
  return !!chatId && !!current && useVoiceCallStore.getState().chatId === chatId && current.session.typeText(text);
}

/** Whether `chatId`'s call takes typed lines now. */
export const takesTyping = (s: Pick<VoiceCallState, "phase" | "chatId" | "voice">, chatId: string | null | undefined): boolean =>
  !!chatId && s.chatId === chatId && callActive(s.phase) && s.voice.canType;

export const useVoiceCallStore = create<VoiceCallState>((set, get) => {
  /** A call in which nothing was said, typed or done leaves no chat behind, if it made one. */
  async function tidy(call: Call): Promise<void> {
    const put = deps().putAwayIfEmpty;
    const voice = call.session.getState();
    if (!put || call.opts.continueChatId || !call.chatReady || call.spoke || voice.transcript.length > 0 || voice.tools.length > 0 || call.writer.pending()) return;
    const id = await call.chatReady.catch(() => null);
    if (!id) return;
    const inCall = () => current !== call && get().chatId === id && callActive(get().phase);
    const gone = await whilePuttingAway(id, () => put({ id, title: call.title, from: call.from, inCall }));
    if (!gone || current !== call) return;
    // What went wrong stays on screen, where the call was started; trying again makes a new chat.
    const ended = get();
    if (ended.phase === "ended" && !ended.voice.ended && !ended.voice.lost) ended.dismiss();
    else set({ chatId: null, arrived: false });
  }

  async function finish(call: Call): Promise<void> {
    call.voiceChat.close();
    call.unwatch?.();
    call.unwatch = null;
    for (const undo of call.release.splice(0)) undo();
    // Release the audio once what is queued (a notice the server ended the call with) has played.
    setTimeout(() => call.audio.close(), Math.max(0, call.audio.playingUntil() - call.now()));
    if (current === call) set({ saving: true });
    // A chat still being created gets the turns when it exists.
    if (call.chatReady) await call.chatReady.catch(() => undefined);
    await call.writer.flush();
    call.tidying = tidy(call);
    if (current !== call) return;
    set({ saving: false, saveError: call.writer.pending() ? get().saveError ?? "Some of the call is not saved. Retry saving before closing or starting another call." : null });
    const s = get();
    if (s.phase === "ended" && !s.voice.ended && !s.voice.lost && !s.saveError && !s.chatError) {
      setTimeout(() => {
        if (current === call) get().dismiss();
      }, ENDED_NOTICE_MS);
    }
  }

  function finishOnce(call: Call): Promise<void> {
    if (!call.finishing) call.finishing = finish(call);
    return call.finishing;
  }

  return {
    phase: "idle",
    voice: initialVoiceState(),
    projectId: null,
    projectName: null,
    chatId: null,
    ordinary: false,
    audience: null,
    chatError: null,
    saveError: null,
    saving: false,
    originChatId: null,
    arrived: false,

    async start(asked) {
      let opts = asked;
      const busy = () => callActive(get().phase) || get().saving || !!current?.writer.pending();
      if (busy()) return;
      // A call in a chat being put away waits, and gets a new chat if it is gone (whilePuttingAway).
      const putting = opts.continueChatId ? puttingAway.get(opts.continueChatId) : undefined;
      if (putting) {
        if (await putting) opts = { ...opts, continueChatId: null, ordinary: false };
        if (busy()) return;
      }
      const d = deps();
      const url = d.sessionUrl();
      if (url === null) {
        set({
          phase: "error",
          chatId: null,
          originChatId: opts.originChatId ?? null,
          arrived: false,
          voice: { ...initialVoiceState(), status: "error", error: "Voice calls need Reliant's cloud; this app has no control plane." },
        });
        return;
      }
      const writer = new TranscriptWriter(d.transcriptSink, {
        onError: (err) => {
          if (current?.writer === writer) set({ saveError: `Some of the call could not be saved to the chat: ${errorText(err)}` });
        },
      });
      let session: VoiceSession | null = null;
      // Fixed here: the person may change organization while the chat is made and its tools are listed.
      const orgId = d.orgId?.() ?? null;
      const voiceChat = createVoiceChat(d.clients, {
        thinkTag: d.thinkTag,
        orgId,
        debounceMs: d.debounceMs,
        onNews: (text, about) => session?.narrate(text, about),
        onSettled: (about) => session?.dropNarration(about),
        // The call may be over by now, so it is shown as well as said.
        onUndelivered: (message) => {
          session?.narrate("What the user asked for did not reach the chat's agent. They can ask again.");
          toast.error(`This did not reach the chat's agent: ${clip(message.slice(HAND_OFF_PREFIX.length), 200)}`);
        },
        beforeSend: () => writer.flush(),
      });
      const audio = d.createAudio();
      const ordinary = !!opts.continueChatId && !!opts.ordinary;
      let audience: ChatAudience = null;
      let audienceAskedAt = -Infinity;
      /** Whether others read the call's chat. Shared once is shared for the call: what was looked up before may still be said. */
      const shared = async (): Promise<boolean> => {
        if (audience) return true;
        audienceAskedAt = Date.now();
        const now = await d.audience(await voiceChat.ready());
        audience ??= now;
        if (audience && current === call) set({ audience });
        return audience !== null;
      };
      let live = false;
      /** The spoken turns of the chat before this call, read once. */
      let before: Promise<string[]> | null = null;
      /** The ordinary chat the call is in, as it is now: read for each connection. */
      let view: Promise<string> = Promise.resolve("");
      const tools = createVoiceTools(voiceChat, { light: d.light, clients: d.toolClients, projectId: opts.projectId, beforeSend: () => writer.flush(), shared, ordinary, newChat: opts.continueChatId ? undefined : { orgId } });
      /** The chat could not be made: said once, as soon as the call can speak. */
      let chatLost = false;
      const sayChatLost = () => {
        const { status } = session!.getState();
        if (!chatLost || status !== "live") return;
        chatLost = false;
        session!.narrate("Reliant could not create this call's chat. Nothing said on this call is saved, and no work can be started from it. After hanging up, the user can press Retry saving to keep what was said.");
      };
      const call: Call = { session: null as unknown as VoiceSession, audio, now: d.now ?? (() => performance.now()), voiceChat, writer, chatReady: null, unwatch: null, release: [], finishing: null, tidying: null, title: voiceChatTitle(), from: d.page?.() ?? null, spoke: false, opts };
      session = new VoiceSession({
        url,
        protocols: () => d.protocols(),
        createSocket: d.createSocket,
        audio,
        tools: {
          ...tools,
          prepare() {
            // What the prompt says of the chat is read beside the tools' list, not after it.
            if (ordinary) view = voiceChat.view().catch(() => "(It could not be read.)");
            else if (opts.continueChatId) before ??= voiceChat.earlierInCall(opts.continueChatId).catch(() => []);
            return tools.prepare();
          },
        },
        prompt: async (said, instructions) => {
          const chat = ordinary ? { id: opts.continueChatId!, view: await view } : undefined;
          const earlier = [...((await before) ?? []), ...said.map((l) => `${l.role === "user" ? "You" : "Reliant"}: ${l.content}`)];
          return frontAgentPrompt({ project: opts.projectName, now: spokenNow(), instructions, earlier, chat, shared: audience !== null });
        },
        now: d.now,
        wallNow: d.wallNow,
        onMicReady: () => {
          const ready = opts.continueChatId ? (ordinary ? voiceChat.join : voiceChat.resume)(opts.continueChatId) : voiceChat.start(opts.projectId, call.title);
          call.chatReady = ready;
          ready.then(
            (chatId) => {
              writer.setChat(chatId);
              if (current !== call) return;
              set({ chatId });
              publishLiveTranscript(get().voice, chatId);
              if (!call.finishing) {
                call.unwatch = d.watchChat(chatId, () => {
                  voiceChat.notifyActivity();
                  if (Date.now() - audienceAskedAt > AUDIENCE_EVERY_MS) void shared().catch(() => undefined);
                });
              }
            },
            (err) => {
              if (current === call) set({ chatError: `The call's chat could not be created: ${errorText(err)}` });
              chatLost = true;
              sayChatLost();
            },
          );
        },
        onTurn: (turn) => writer.add(turn),
        onChange: (voice) => {
          if (voice.partial) call.spoke = true;
          if (current !== call) return;
          set({ voice, phase: phaseOf(voice.status) });
          publishLiveTranscript(voice, get().chatId);
          // The sound says "go ahead" the moment the call listens, the first time and after a drop.
          if (voice.status === "live" && !live) audio.cue?.();
          live = voice.status === "live";
          sayChatLost();
          if (voice.status === "ended" || voice.status === "error") void finishOnce(call);
        },
      });
      call.session = session;
      current = call;
      if (d.onConnectionDoubt) call.release.push(d.onConnectionDoubt(() => session?.reconnect()));
      if (d.keepAwake) call.release.push(d.keepAwake());
      publishLiveTranscript(initialVoiceState(), opts.continueChatId ?? null);
      set({
        phase: "starting",
        voice: { ...initialVoiceState(), status: "connecting" },
        projectId: opts.projectId,
        projectName: opts.projectName,
        chatId: opts.continueChatId ?? null,
        ordinary,
        audience: null,
        chatError: null,
        saveError: null,
        saving: false,
        originChatId: opts.originChatId ?? null,
        arrived: false,
      });
      await session.start();
    },

    async hangUp() {
      const call = current;
      if (!call) return;
      call.session.stop();
      await finishOnce(call);
    },

    async retrySave() {
      const call = current;
      if (!call || get().saving || callActive(get().phase)) return;
      await finishOnce(call);
      set({ saving: true });
      try {
        if (!get().chatId && call.writer.pending()) {
          const chatId = call.opts.continueChatId ? await (call.opts.ordinary ? call.voiceChat.join : call.voiceChat.resume)(call.opts.continueChatId) : await call.voiceChat.start(call.opts.projectId, call.title);
          call.writer.setChat(chatId);
          set({ chatId, chatError: null });
          publishLiveTranscript(get().voice, chatId);
        }
        await call.writer.flush();
        if (!call.writer.pending()) set({ saveError: null });
      } catch (err) {
        set({ saveError: `The call could not be saved: ${errorText(err)}` });
      } finally {
        set({ saving: false });
      }
    },

    async retry() {
      const call = current;
      if (!call) return;
      await finishOnce(call);
      await call.tidying;
      // Retrying a call that never got its chat creates one; one that did continues it.
      const chatId = get().chatId;
      await get().start({ ...call.opts, continueChatId: chatId ?? call.opts.continueChatId ?? null });
    },

    dismiss() {
      if (callActive(get().phase) || get().saving || current?.writer.pending()) return;
      // The timeline keeps the call's last rows: a saved one may still be on its way down the chat's stream.
      current = null;
      set({ phase: "idle", voice: initialVoiceState(), chatId: null, ordinary: false, audience: null, chatError: null, saveError: null });
    },

    setMuted(muted) {
      current?.session.setMuted(muted);
    },

    setArrived() {
      set({ arrived: true });
    },
  };
});

/** Tests: forget the current call and reset the store. */
export function resetVoiceCallForTests(): void {
  current = null;
  puttingAway.clear();
  publishLiveTranscript(initialVoiceState(), null);
  useVoiceCallStore.setState({
    phase: "idle",
    voice: initialVoiceState(),
    projectId: null,
    projectName: null,
    chatId: null,
    ordinary: false,
    audience: null,
    chatError: null,
    saveError: null,
    saving: false,
    originChatId: null,
    arrived: false,
  });
}
