// Copyright (c) 2026 Reliant Labs

/**
 * What is sent of the audio kept before the voice server was ready. Kept
 * audio is worked through at about the speed it was said, so every second of
 * silence in it makes the first answer a second later. Long silences are
 * shortened, and audio with no speech in it is not sent at all.
 *
 * Silence is judged against the room: a steady fan is as quiet as a still
 * room. What could be speech is kept, whole, with what is right around it.
 */

import type { MicFrame } from "./audio";
import { INPUT_SAMPLE_RATE } from "./voiceProtocol";

export type HeldFrame = Pick<MicFrame, "pcm" | "rms">;

/** Kept before speech, for a soft first sound, and after it, for a soft last one. */
const AROUND_SPEECH_MS = 320;
/** Below this it is silence in any room. */
const STILL = 0.002;
/**
 * The room is the quietest tenth of the audio; a sound this much above it may
 * be speech. Low on purpose: a room whose noise comes and goes keeps its
 * silence, and the wait with it, rather than lose a quiet speaker's words.
 */
const ABOVE_ROOM = 1.2;
/** Louder than this may be speech whatever the room: someone may have talked without a pause. */
const MAYBE_SPEECH = 0.02;

const msOf = (f: HeldFrame) => (f.pcm.byteLength / 2 / INPUT_SAMPLE_RATE) * 1000;

/** The frames of `held` to send, in order. */
export function withoutLongSilence(held: readonly HeldFrame[]): HeldFrame[] {
  if (held.length === 0) return [];
  const room = held.map((f) => f.rms).sort((a, b) => a - b)[Math.floor((held.length - 1) / 10)];
  const silent = Math.max(STILL, Math.min(room * ABOVE_ROOM, MAYBE_SPEECH));
  /** How far each frame is from the nearest one that may be speech. */
  const away = held.map(() => Infinity);
  const measure = (order: number[]) => {
    let since = Infinity;
    for (const i of order) {
      since = held[i].rms > silent ? 0 : since + msOf(held[i]);
      away[i] = Math.min(away[i], since);
    }
  };
  const order = held.map((_, i) => i);
  measure(order);
  measure(order.reverse());
  return held.filter((_, i) => away[i] <= AROUND_SPEECH_MS);
}
