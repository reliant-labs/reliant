// Copyright (c) 2026 Reliant Labs

/**
 * The microphone with control-plane's speech-to-text session behind it
 * (internal/voicesession, `/v1/voice/session/dictation`): linear16 audio up,
 * words down. No model, no chat, nothing stored.
 *
 * The microphone opens first and the session after it, so refusing the
 * microphone costs nothing. What is said until the session takes audio is
 * kept, and sent first.
 */

import { queryOptions, useQuery } from "@tanstack/react-query";
import { getAuthTokenProvider } from "../../api/authProvider";
import { trackEvent } from "../../lib/analytics";
import { controlPlaneBaseUrl } from "../../lib/connect";
import { queryClient } from "../../lib/query-client";
import { floatToLinear16, micProblemOf } from "./audio";
import { micProblemNotice, stopNotice, type CallProblem } from "./callProblem";
import type { DictationEvents, DictationSource, OpenDictation } from "./dictation";
import { openMicrophone, prepareMicrophone, type MicReport } from "./microphone";
import { bearerProtocols, INPUT_SAMPLE_RATE, voiceSessionUrl, type SessionErrorCode } from "./voiceProtocol";
import type { SocketFactory, SocketLike } from "./voiceSession";

type DoneReason = "stopped" | "idle" | "max_duration" | "credit_exhausted" | "spend_cap_reached" | "error";

type ServerEvent =
  | { type: "session" | "ready" }
  | { type: "partial" | "final"; text: string }
  | { type: "done"; reason: DoneReason; message?: string }
  | { type: "error"; code?: SessionErrorCode; message: string };

export interface DictationSourceDeps {
  /** ws(s)://…/v1/voice/session/dictation. */
  url: () => string;
  protocols: () => Promise<string[]>;
  createSocket: SocketFactory;
  askForMicrophone: () => Promise<MediaStream>;
  /** Asks the server whether it knows dictation at all: an older one does not. */
  supported: () => Promise<boolean>;
  /** Told how the microphone went, once per recording. */
  onMicDone?: (report: MicReport) => void;
}

const OPEN = 1;
/** A session that takes no audio by now is given up. */
const CONNECT_WITHIN_MS = 15_000;
/** How long a stop waits for the last words. The server takes no longer either. */
const LAST_WORDS_WITHIN_MS = 3_000;
/** The microphone is read to this long after a stop: the end of the last word is still on its way. */
const LAST_SOUND_MS = 100;
/** How long a microphone that gives nothing more is waited for after that. */
const LAST_SOUND_WITHIN_MS = 500;

/** So much sound without a word: the person is told, since another language than English gives none. */
const UNHEARD_MS = 5_000;
/** Speech is louder than this. */
const SOUND_RMS = 0.02;
/** So much sound lost while recording is worth telling: a word is about as long. Below it the clocks' own differences show. */
const MISSING_MS = 500;
const MISSING: CallProblem = { title: "Some words may be missing.", detail: "The microphone's sound had gaps. Check your text before you send it." };
const ENGLISH_ONLY = "Dictation understands English only for now.";

const again = { kind: "retry", label: "Try again" } as const;

function refusal(code: SessionErrorCode | undefined, message: string): CallProblem {
  if (code === "concurrent_limit") return { title: "You are already dictating elsewhere.", detail: "Stop it in your other tab or device, then try again.", action: again };
  return { ...stopNotice(message || "Dictation could not start.", code), ...(code === "unavailable" || !code ? { action: again } : {}) };
}

export function dictationSource(deps: DictationSourceDeps): OpenDictation {
  return (events: DictationEvents): DictationSource => {
    let closed = false;
    let stream: MediaStream | null = null;
    let mic: ReturnType<typeof openMicrophone> | null = null;
    let ws: SocketLike | null = null;
    let level = 0;
    /** What was said before the session took audio. Null once it does. */
    let kept: ArrayBuffer[] | null = [];
    let finished: Promise<void> | null = null;
    let lastWordsIn = () => {};
    /** performance.now() of the last sample read. */
    let heardUntil = 0;
    let onHeard = () => {};
    let timer: ReturnType<typeof setTimeout> | undefined;
    /** How long there has been sound since the last word; null until the server hears it. */
    let unheardMs: number | null = null;
    /** Sound was lost while it recorded. What passed before the first sample is not: the person was not told to speak yet. */
    let missing = false;

    function after(ms: number, then: () => void): void {
      clearTimeout(timer);
      timer = setTimeout(then, ms);
    }

    function closeMic(): void {
      const report = mic?.stop();
      mic = null;
      if (report) {
        missing = report.behindMs - report.startLostMs > MISSING_MS;
        deps.onMicDone?.(report);
      }
      level = 0;
      stream?.getTracks().forEach((t) => t.stop());
      stream = null;
    }

    function close(): void {
      closed = true;
      clearTimeout(timer);
      closeMic();
      kept = null;
      if (ws) {
        ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null;
        ws.close(1000);
        ws = null;
      }
      lastWordsIn();
    }

    function fail(problem: CallProblem): void {
      if (closed) return;
      close();
      events.onProblem(missing && !problem.detail ? { ...problem, detail: MISSING.title } : problem);
    }

    /** The last words are in. Where some may be missing, the person looks at them before they are sent. */
    function end(): void {
      closeMic(); // it may still be open, and only then says what was lost
      if (missing) fail(MISSING);
      else close();
    }

    const dropped = () => fail({ title: "Connection lost. Your text is kept.", detail: "The last words may be missing.", action: again });

    function onEvent(event: ServerEvent): void {
      if (event.type === "ready") unheardMs = 0;
      else if (event.type === "partial" || event.type === "final") {
        if (event.text) unheardMs = 0;
        events.onWords(event.text, event.type === "final");
      }
      else if (event.type === "error") fail(refusal(event.code, event.message));
      else if (event.type === "done") {
        if (event.reason === "stopped" || (finished && event.reason !== "error")) return end();
        const billing = event.reason === "credit_exhausted" || event.reason === "spend_cap_reached" ? event.reason : undefined;
        fail({ ...stopNotice(event.message || "Dictation stopped.", billing), ...(unheardMs !== null && unheardMs >= UNHEARD_MS ? { detail: ENGLISH_ONLY } : {}) });
      }
    }

    /** A timer alone would not do: after a moment the page was busy it runs out before the sound that waited is read. */
    async function hearUntil(at: number): Promise<void> {
      await new Promise((resolve) => setTimeout(resolve, LAST_SOUND_MS));
      if (closed || heardUntil >= at) return;
      await new Promise<void>((resolve) => {
        onHeard = () => heardUntil >= at && resolve();
        setTimeout(resolve, LAST_SOUND_WITHIN_MS);
      });
    }

    function listen(samples: Float32Array, at: number): void {
      const { pcm, rms } = floatToLinear16(samples);
      level = rms;
      if (kept) kept.push(pcm);
      else if (ws?.readyState === OPEN) ws.send(pcm);
      heardUntil = at;
      onHeard();
      if (unheardMs === null || rms < SOUND_RMS) return;
      const before = unheardMs;
      unheardMs += (samples.length / INPUT_SAMPLE_RATE) * 1000;
      if (before < UNHEARD_MS && unheardMs >= UNHEARD_MS) events.onUnheard(`No words recognised. ${ENGLISH_ONLY}`);
    }

    async function connect(): Promise<void> {
      after(CONNECT_WITHIN_MS, dropped);
      const protocols = await deps.protocols();
      if (closed) return;
      const socket = deps.createSocket(deps.url(), protocols);
      ws = socket;
      socket.binaryType = "arraybuffer";
      let opened = false;
      socket.onopen = () => {
        opened = true;
        clearTimeout(timer);
        kept?.forEach((pcm) => socket.send(pcm));
        kept = null;
        if (finished && !mic) stopAndWait(socket);
      };
      socket.onmessage = ({ data }) => {
        if (typeof data !== "string") return;
        try {
          onEvent(JSON.parse(data) as ServerEvent);
        } catch {
          // not an event of this protocol
        }
      };
      socket.onclose = () => {
        if (opened) return dropped();
        // A browser does not say why a socket did not open: an older server looks like a lost network.
        void deps
          .supported()
          .catch(() => true)
          .then((supported) =>
            fail(supported ? { title: "Dictation could not connect.", detail: "Check your connection, then try again.", action: again } : { title: "Dictation isn't available here yet." }),
          );
      };
    }

    function stopAndWait(socket: SocketLike): void {
      socket.send(JSON.stringify({ type: "stop" }));
      after(LAST_WORDS_WITHIN_MS, end);
    }

    async function start(): Promise<void> {
      prepareMicrophone(); // if the tap came without any sign before it
      try {
        const asked = await deps.askForMicrophone();
        if (closed) return asked.getTracks().forEach((t) => t.stop());
        stream = asked;
        asked.getTracks().forEach((t) => (t.onended = () => !finished && fail(micProblemNotice("unavailable"))));
        mic = openMicrophone(asked, listen);
        await mic.started;
      } catch (err) {
        return fail(micProblemNotice(micProblemOf(err)));
      }
      if (closed) return;
      events.onListening();
      await connect().catch(() => dropped());
    }
    void start();

    return {
      finish() {
        finished ??= new Promise((resolve) => {
          if (closed || !mic) {
            close();
            return resolve(); // nothing was said yet
          }
          lastWordsIn = resolve;
          void hearUntil(performance.now() + LAST_SOUND_MS).then(() => {
            if (closed) return;
            closeMic();
            if (ws?.readyState === OPEN && !kept) stopAndWait(ws);
            else after(LAST_WORDS_WITHIN_MS, dropped); // the server has heard nothing yet
          });
        });
        return finished;
      },
      close,
      level: () => level,
    };
  };
}

const dictationUrl = () => `${voiceSessionUrl(controlPlaneBaseUrl() ?? "")}/dictation`;

/** What the server says of itself, for ten minutes: a deploy may bring dictation. It fails when the server cannot be asked. */
const support = queryOptions({
  queryKey: ["dictation-support"],
  queryFn: async () => {
    const answer = await fetch(dictationUrl().replace(/^ws/, "http"));
    const said = (await answer.json().catch(() => null)) as { type?: unknown } | null;
    return answer.ok && said?.type === "dictation_capabilities";
  },
  staleTime: 10 * 60_000,
  retry: false,
});

/** Whether to offer dictation: not before the server has answered, nor when it has none. One that could not be asked may have it. */
export function useCanDictate(): boolean {
  const { data, isError } = useQuery({ ...support, enabled: controlPlaneBaseUrl() !== null }, queryClient);
  return data ?? isError;
}

export const openDictation: OpenDictation = dictationSource({
  url: dictationUrl,
  protocols: async () => bearerProtocols(await getAuthTokenProvider().getToken()),
  // A real WebSocket is a SocketLike; its handlers are just typed narrower.
  createSocket: (url, protocols) => new WebSocket(url, protocols) as unknown as SocketLike,
  askForMicrophone: () => {
    // An insecure origin has no mediaDevices at all.
    if (!navigator.mediaDevices?.getUserMedia) return Promise.reject(new Error("no microphone here"));
    return navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } });
  },
  supported: () => queryClient.fetchQuery({ ...support, staleTime: 0 }),
  onMicDone: (report) => trackEvent("dictation_mic", report),
});
