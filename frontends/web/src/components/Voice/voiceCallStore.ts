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
import { createVoiceChat, type VoiceChat, type VoiceChatClients } from "./voiceChat";
import { VoiceSession, initialVoiceState, type SocketFactory, type VoiceState } from "./voiceSession";
import { createVoiceTools } from "./voiceTools";
import type { ClientToolClients } from "./clientTools";
import type { LightToolClient } from "./lightTools";
import { currentSessionOwner, isCurrentSessionOwner, type SessionOwner } from "../../lib/auth/sessionOwner";
import { onBeforeChatSend } from "../../lib/beforeChatSend";
import { holdReloads } from "../../lib/lazyRoute";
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
  /** Capture the current organization before creating a general chat, or throw if unavailable. */
  generalOrg(): string;
  /** Calls back when a live connection may have died unnoticed (the network came back, the page was frozen). Returns the stop. */
  onConnectionDoubt?(cb: () => void): () => void;
  /** Keeps the screen on for the call (a phone that sleeps drops it). Returns the release. */
  keepAwake?(): () => void;
  /** Has the browser ask before a reload or a closed tab ends the call. Returns the release. */
  askBeforeLeaving?(): () => void;
  /** Overrides for tests. */
  now?: () => number;
  wallNow?: () => number;
  debounceMs?: number;
}

export interface StartCallOptions {
  projectId: string | null;
  projectName: string | null;
  /** Hold the call in this chat instead of creating one. */
  continueChatId?: string | null;
  /** That chat is an ordinary one of the person's, not a phone chat. */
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
  /** Earlier calls whose last words are still being saved, while the page stays open. */
  earlierUnsaved: number;
  /** Saving one of them has failed so far; it is tried again (AwayCallBar says so). */
  earlierFailed: boolean;
  /** The chat whose composer started the call: it shows the call until the call's own chat is open. */
  originChatId: string | null;
  /** The call's chat has been on screen, or the person went elsewhere first: the origin composer is done with the call, and nothing opens the chat by itself. */
  arrived: boolean;
  start(opts: StartCallOptions): Promise<void>;
  /** Hang up; resolves once the transcript is saved. */
  hangUp(): Promise<void>;
  /** Retry saving retained turns without starting another call. */
  retrySave(): Promise<void>;
  /** Try to save the earlier calls' words again now. */
  retryEarlier(): void;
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

/** How long between tries to save an earlier call's words: twice as long each time, up to a minute. */
const SAVE_AGAIN_MS = 5_000;
const SAVE_AGAIN_AT_MOST_MS = 60_000;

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
  /** The chat it is in, once known. */
  chatId: string | null;
  /** Earlier calls in the same chat are saved: only then may this one's words go there, after theirs. */
  after: Promise<unknown>;
  /** Once another call follows: all of this one is saved. */
  saved: Promise<void> | null;
  /** The account that called. */
  owner: SessionOwner;
  /** Ends the wait before its words are saved again. */
  saveNow: () => void;
  saveFailed: boolean;
  unwatch: (() => void) | null;
  /** Undoes what the call holds on the page (listeners, the screen lock). */
  release: Array<() => void>;
  finishing: Promise<void> | null;
  opts: StartCallOptions;
  /** General chat auto-open is only for the account and org that started it. */
  canAutoOpen: () => boolean;
}

let current: Call | null = null;
/** Ended calls that another one has followed, until all they heard is saved. */
const earlier = new Set<Call>();
/** A failed preflight has no session yet, but Retry must start the same request. */
let failedStart: StartCallOptions | null = null;

/** Who keeps "Call ended" up past its time, and what clears it once nobody does. */
let noticeHolds = 0;
let heldClear: (() => void) | null = null;

/** Keeps "Call ended" on screen while its Call again is being answered: the button goes with it. Returns the release. */
export function holdEndedNotice(): () => void {
  noticeHolds++;
  return () => {
    if (--noticeHolds > 0) return;
    const clear = heldClear;
    heldClear = null;
    clear?.();
  };
}

/** How loud the call is right now, 0..1 (the level meter reads it every frame). */
export function callLevel(): number {
  return current?.session.level() ?? 0;
}

/** Can the call still open itself in the originating account/organization? */
export function canAutoOpenCall(chatId: string): boolean {
  return !!current && useVoiceCallStore.getState().chatId === chatId && current.canAutoOpen();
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
    await call.after;
    await call.writer.flush();
    if (current !== call) return;
    set({ saving: false, saveError: call.writer.pending() ? get().saveError ?? "Some of the call is not saved. Retry saving before you close this page." : null });
    const s = get();
    if (s.phase === "ended" && !s.voice.ended && !s.voice.lost && !s.saveError && !s.chatError) {
      setTimeout(() => {
        const clear = () => {
          if (current === call) get().dismiss();
        };
        if (noticeHolds > 0) heldClear = clear;
        else clear();
      }, ENDED_NOTICE_MS);
    }
  }

  function finishOnce(call: Call): Promise<void> {
    if (!call.finishing) call.finishing = finish(call);
    return call.finishing;
  }

  /** The call's chat: the one it has, or was to have, made if that failed. */
  async function chatOf(call: Call): Promise<string> {
    const { opts, voiceChat } = call;
    try {
      if (call.chatReady) return await call.chatReady;
    } catch {
      // It is made again below.
    }
    call.chatReady = opts.continueChatId ? (!opts.projectId || opts.ordinary ? voiceChat.join : voiceChat.resume)(opts.continueChatId) : voiceChat.start(opts.projectId);
    return call.chatReady;
  }

  /**
   * Another call follows `call`: its words go on being saved, in its own chat,
   * until they all are. Never for another account than the one that called.
   */
  async function saveBehind(call: Call): Promise<void> {
    earlier.add(call);
    tellEarlier();
    await finishOnce(call);
    for (let wait = SAVE_AGAIN_MS; call.writer.pending() && isCurrentSessionOwner(call.owner); wait = Math.min(wait * 2, SAVE_AGAIN_AT_MOST_MS)) {
      try {
        call.writer.setChat(await chatOf(call));
        await call.writer.flush();
      } catch {
        // Tried again below.
      }
      if (!call.writer.pending()) break;
      call.saveFailed = true;
      tellEarlier();
      await new Promise<void>((resolve) => {
        call.saveNow = resolve;
        setTimeout(resolve, wait);
      });
    }
    if (earlier.delete(call)) tellEarlier();
  }

  const tellEarlier = () => set({ earlierUnsaved: earlier.size, earlierFailed: [...earlier].some((c) => c.saveFailed) });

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
    earlierUnsaved: 0,
    earlierFailed: false,
    originChatId: null,
    arrived: false,

    async start(opts) {
      if (callActive(get().phase)) return;
      const previous = current;
      if (previous && (get().saving || previous.writer.pending())) previous.saved = saveBehind(previous);
      const after = Promise.all([...earlier].filter((c) => c.chatId !== null && c.chatId === opts.continueChatId).map((c) => c.saved));
      const d = deps();
      // General chats always use their own conversation agent, including a new private call.
      const ordinary = !opts.projectId || (!!opts.continueChatId && !!opts.ordinary);
      const initial = {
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
      };
      current = null;
      failedStart = null;
      const fail = (error: string) => {
        failedStart = opts;
        set({ ...initial, phase: "error", voice: { ...initialVoiceState(), status: "error", error } });
      };
      const url = d.sessionUrl();
      if (url === null) {
        fail("Voice calls need Reliant's cloud; this app has no control plane.");
        return;
      }
      let generalOrgId: string | null = null;
      try {
        if (!opts.projectId && !opts.continueChatId) {
          generalOrgId = d.generalOrg();
          if (!generalOrgId) throw new Error("Your organization is not available yet. Try again.");
        }
      } catch (err) {
        fail(errorText(err));
        return;
      }
      const writer = new TranscriptWriter(d.transcriptSink, {
        onError: (err) => {
          if (current?.writer === writer) set({ saveError: `Some of the call could not be saved to the chat: ${errorText(err)}` });
        },
      });
      let session: VoiceSession | null = null;
      // Fixed here: the person may change organization while the chat is made and its tools are listed.
      const orgId = generalOrgId ?? d.orgId?.() ?? null;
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
      const tools = createVoiceTools(voiceChat, { light: d.light, clients: d.toolClients, projectId: opts.projectId, beforeSend: () => writer.flush(), shared, ordinary, newChat: opts.continueChatId || !opts.projectId ? undefined : { projectId: opts.projectId, orgId } });
      /** The chat could not be made: said once, as soon as the call can speak. */
      let chatLost = false;
      const sayChatLost = () => {
        const { status } = session!.getState();
        if (!chatLost || status !== "live") return;
        chatLost = false;
        session!.narrate("Reliant could not create this call's chat. Nothing said on this call is saved, and no work can be started from it. After hanging up, the user can press Retry saving to keep what was said.");
      };
      const owner = currentSessionOwner();
      const canAutoOpen = () => {
        if (generalOrgId === null) return true;
        if (!isCurrentSessionOwner(owner)) return false;
        try { return d.generalOrg() === generalOrgId; } catch { return false; }
      };
      const call: Call = { session: null as unknown as VoiceSession, audio, now: d.now ?? (() => performance.now()), voiceChat, writer, chatReady: null, chatId: opts.continueChatId ?? null, after, saved: null, owner, saveNow: () => {}, saveFailed: false, unwatch: null, release: [], finishing: null, opts, canAutoOpen };
      session = new VoiceSession({
        url,
        protocols: () => d.protocols(),
        createSocket: d.createSocket,
        audio,
        tools: {
          ...tools,
          prepare() {
            // What the prompt says of the chat is read beside the tools' list, not after it.
            if (ordinary && opts.continueChatId) view = voiceChat.view().catch(() => "(It could not be read.)");
            else if (opts.continueChatId) before ??= voiceChat.earlierInCall(opts.continueChatId).catch(() => []);
            return tools.prepare();
          },
        },
        prompt: async (said, instructions, context) => {
          const chat = ordinary && opts.continueChatId ? { id: opts.continueChatId, view: await view } : undefined;
          const earlier = [...((await before) ?? []), ...said.map((l) => `${l.role === "user" ? "You" : "Reliant"}: ${l.content}`)];
          return frontAgentPrompt({ project: opts.projectName, ordinary, now: spokenNow(), instructions, context, earlier, chat, shared: audience !== null });
        },
        now: d.now,
        wallNow: d.wallNow,
        onMicReady: () => {
          if (generalOrgId !== null && !isCurrentSessionOwner(owner)) {
            throw new Error("Your account changed while opening the microphone. Start a new call in your current account.");
          }
          const ready = opts.continueChatId ? (ordinary ? voiceChat.join : voiceChat.resume)(opts.continueChatId) : voiceChat.start(opts.projectId);
          call.chatReady = ready;
          ready.then(
            (chatId) => {
              call.chatId = chatId;
              void after.then(() => writer.setChat(chatId));
              if (current !== call) return;
              set({ chatId, ...(!call.canAutoOpen() ? { arrived: true } : {}) });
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
      if (d.askBeforeLeaving) call.release.push(d.askBeforeLeaving());
      publishLiveTranscript(initialVoiceState(), opts.continueChatId ?? null);
      set({
        phase: "starting",
        voice: { ...initialVoiceState(), status: "connecting" },
        ...initial,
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
          const chatId = call.opts.continueChatId ? await ((!call.opts.projectId || call.opts.ordinary) ? call.voiceChat.join : call.voiceChat.resume)(call.opts.continueChatId) : await call.voiceChat.start(call.opts.projectId);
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

    retryEarlier() {
      earlier.forEach((call) => call.saveNow());
    },

    async retry() {
      const call = current;
      if (!call) {
        if (failedStart) await get().start(failedStart);
        return;
      }
      // Retrying a call that never got its chat creates one; one that did continues it.
      const chatId = get().chatId;
      await get().start({ ...call.opts, continueChatId: chatId ?? call.opts.continueChatId ?? null });
    },

    dismiss() {
      if (callActive(get().phase) || get().saving || current?.writer.pending()) return;
      // The timeline keeps the call's last rows: a saved one may still be on its way down the chat's stream.
      current = null;
      failedStart = null;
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

/** A reload would end the call, or lose its words that are not saved yet. */
holdReloads({
  held: () => {
    const s = useVoiceCallStore.getState();
    return callActive(s.phase) || s.saving || s.earlierUnsaved > 0 || !!current?.writer.pending();
  },
  subscribe: useVoiceCallStore.subscribe,
});

/** Tests: forget the current call and reset the store. */
export function resetVoiceCallForTests(): void {
  current = null;
  heldClear = null;
  earlier.clear();
  failedStart = null;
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
    earlierUnsaved: 0,
    earlierFailed: false,
    originChatId: null,
    arrived: false,
  });
}
