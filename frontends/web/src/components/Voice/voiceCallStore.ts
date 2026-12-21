// Copyright (c) 2026 Reliant Labs

/**
 * The app's one voice call: its session, its voice chat, the transcript
 * writes and the voice chat's update stream, behind a small store the call
 * UI reads (VoiceCallDock, VoiceMicButton).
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
 *      whoever ended it.
 *
 * Everything outside the browser tab is a dependency (VoiceCallDeps), set by
 * voiceCallRuntime.ts in the app and by tests with configureVoiceCall.
 */

import { create } from "zustand";
import type { AudioIO } from "./audio";
import { FRONT_AGENT_GREETING, FRONT_AGENT_GREETING_CONTINUED, frontAgentPrompt } from "./frontAgentPrompt";
import { TranscriptWriter, type TranscriptSink } from "./transcriptWriter";
import { createVoiceChat, type VoiceChat, type VoiceChatClients } from "./voiceChat";
import { VoiceSession, initialVoiceState, type SocketFactory, type VoiceState } from "./voiceSession";
import { createVoiceTools } from "./voiceTools";

export interface VoiceCallDeps {
  /** The voice session's ws(s) URL; null when this app has no control plane. */
  sessionUrl(): string | null;
  protocols(): Promise<string[]>;
  createSocket: SocketFactory;
  createAudio(): AudioIO;
  clients: VoiceChatClients;
  transcriptSink: TranscriptSink;
  /** Watches a chat's update stream: onActivity on every event. Returns the stop. */
  watchChat(chatId: string, onActivity: () => void): () => void;
  /** The model tag the voice chat's delegate runs on. */
  thinkTag: string;
  /** Overrides for tests. */
  now?: () => number;
  wallNow?: () => number;
  debounceMs?: number;
}

export interface StartCallOptions {
  projectId: string;
  projectName: string;
  /** Continue this voice chat instead of creating one. */
  continueChatId?: string | null;
}

export type CallPhase = "idle" | "starting" | "live" | "ended" | "error";

export interface VoiceCallState {
  phase: CallPhase;
  voice: VoiceState;
  projectId: string | null;
  projectName: string | null;
  /** The call's voice chat, once it exists. */
  chatId: string | null;
  /** The voice chat could not be created or read. */
  chatError: string | null;
  /** Transcript turns could not be saved (the last error). */
  saveError: string | null;
  /** The transcript is being written after the call ended. */
  saving: boolean;
  /** The mobile call sheet is open. */
  sheetOpen: boolean;
  start(opts: StartCallOptions): Promise<void>;
  /** Hang up; resolves once the transcript is saved. */
  hangUp(): Promise<void>;
  /** Retry saving retained turns without starting another call. */
  retrySave(): Promise<void>;
  /** Start the last call again (a retryable failure). */
  retry(): Promise<void>;
  /** Clear an ended or failed call. */
  dismiss(): void;
  setSheetOpen(open: boolean): void;
}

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

function phaseOf(status: VoiceState["status"]): CallPhase {
  return status === "connecting" ? "starting" : status;
}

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
  finishing: Promise<void> | null;
  opts: StartCallOptions;
}

let current: Call | null = null;

export const useVoiceCallStore = create<VoiceCallState>((set, get) => {
  async function finish(call: Call): Promise<void> {
    call.voiceChat.close();
    call.unwatch?.();
    call.unwatch = null;
    // Release the audio once what is queued (a notice the server ended the call with) has played.
    setTimeout(() => call.audio.close(), Math.max(0, call.audio.playingUntil() - call.now()));
    if (current === call) set({ saving: true });
    // A chat still being created gets the turns when it exists.
    if (call.chatReady) await call.chatReady.catch(() => undefined);
    await call.writer.flush();
    if (current === call) set({ saving: false, saveError: call.writer.pending() ? get().saveError ?? "Some of the call is not saved. Retry saving before closing or starting another call." : null });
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
    chatError: null,
    saveError: null,
    saving: false,
    sheetOpen: false,

    async start(opts) {
      const phase = get().phase;
      if (phase === "starting" || phase === "live" || get().saving || current?.writer.pending()) return;
      const d = deps();
      const url = d.sessionUrl();
      if (url === null) {
        set({
          phase: "error",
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
      const voiceChat = createVoiceChat(d.clients, {
        thinkTag: d.thinkTag,
        debounceMs: d.debounceMs,
        onNews: (text) => session?.narrate(text),
      });
      const audio = d.createAudio();
      const call: Call = { session: null as unknown as VoiceSession, audio, now: d.now ?? (() => performance.now()), voiceChat, writer, chatReady: null, unwatch: null, finishing: null, opts };
      session = new VoiceSession({
        url,
        protocols: () => d.protocols(),
        createSocket: d.createSocket,
        audio,
        tools: createVoiceTools(voiceChat),
        greeting: opts.continueChatId ? FRONT_AGENT_GREETING_CONTINUED : FRONT_AGENT_GREETING,
        prompt: async () => {
          const earlier = opts.continueChatId ? await voiceChat.earlierInCall(opts.continueChatId).catch(() => []) : [];
          return frontAgentPrompt({ project: opts.projectName, today: new Date().toDateString(), earlier });
        },
        now: d.now,
        wallNow: d.wallNow,
        onMicReady: () => {
          const ready = opts.continueChatId ? voiceChat.resume(opts.continueChatId) : voiceChat.start(opts.projectId);
          call.chatReady = ready;
          ready.then(
            (chatId) => {
              writer.setChat(chatId);
              if (current !== call) return;
              set({ chatId });
              if (!call.finishing) call.unwatch = d.watchChat(chatId, () => voiceChat.notifyActivity());
            },
            (err) => {
              if (current === call) set({ chatError: `The call's chat could not be created: ${errorText(err)}` });
            },
          );
        },
        onTurn: (turn) => writer.add(turn),
        onChange: (voice) => {
          if (current !== call) return;
          set({ voice, phase: phaseOf(voice.status) });
          if (voice.status === "ended" || voice.status === "error") void finishOnce(call);
        },
      });
      call.session = session;
      current = call;
      set({
        phase: "starting",
        voice: { ...initialVoiceState(), status: "connecting" },
        projectId: opts.projectId,
        projectName: opts.projectName,
        chatId: opts.continueChatId ?? null,
        chatError: null,
        saveError: null,
        saving: false,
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
      if (!call || get().saving || get().phase === "starting" || get().phase === "live") return;
      await finishOnce(call);
      set({ saving: true });
      try {
        if (!get().chatId && call.writer.pending()) {
          const chatId = call.opts.continueChatId ? await call.voiceChat.resume(call.opts.continueChatId) : await call.voiceChat.start(call.opts.projectId);
          call.writer.setChat(chatId);
          set({ chatId, chatError: null });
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
      // Retrying a call that never got its chat creates one; one that did continues it.
      const chatId = get().chatId;
      await get().start({ ...call.opts, continueChatId: chatId ?? call.opts.continueChatId ?? null });
    },

    dismiss() {
      const phase = get().phase;
      if (phase === "starting" || phase === "live" || get().saving || current?.writer.pending()) return;
      current = null;
      set({ phase: "idle", voice: initialVoiceState(), chatError: null, saveError: null, sheetOpen: false });
    },

    setSheetOpen(open) {
      set({ sheetOpen: open });
    },
  };
});

/** Tests: forget the current call and reset the store. */
export function resetVoiceCallForTests(): void {
  current = null;
  useVoiceCallStore.setState({
    phase: "idle",
    voice: initialVoiceState(),
    projectId: null,
    projectName: null,
    chatId: null,
    chatError: null,
    saveError: null,
    saving: false,
    sheetOpen: false,
  });
}
