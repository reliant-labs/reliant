// Copyright (c) 2026 Reliant Labs

/**
 * What is sent of the audio kept before the voice server was ready. Kept
 * audio is worked through at about the speed it was said, so every second of
 * silence in it makes the first answer a second later. Long silences are
 * shortened, and audio with no speech in it is not sent at all when there is
 * enough background evidence.
 *
 * A short clip may be all speech, so it is no evidence of the room by itself.
 * Only what comes after it can tell: a steady start is left out once something
 * much louder follows. Until then it waits, though no longer than it takes to
 * have MIN_ROOM_AUDIO_MS of sound, and is then sent whole.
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
/** Short clips may be entirely speech, not enough evidence of the room. */
const MIN_ROOM_AUDIO_MS = 2_000;
/** A start is steady while its loudest sound is no more than this much above its quietest. */
const STEADY = 1.5;
/** A steady start is the room only if it lasts this long: a drawn-out syllable is as even, for up to 0.4 s in recorded clips. */
const MIN_STEADY_MS = 640;
/** What follows a steady start is speech, and the start the room, when it is this much louder. */
const MUCH_LOUDER = 3;
/** Louder than this may be speech whatever the room: someone may have talked without a pause. */
const MAYBE_SPEECH = 0.02;

const msOf = (f: HeldFrame) => (f.pcm.byteLength / 2 / INPUT_SAMPLE_RATE) * 1000;

const lengthOf = (held: readonly HeldFrame[]) => held.reduce((ms, f) => ms + msOf(f), 0);

/**
 * The frames of `held` to send, in order. Null: more sound is needed to tell,
 * so ask again with the next frame (`waited`).
 */
export function heldToSend(held: readonly HeldFrame[], waited: boolean): HeldFrame[] | null {
  if (lengthOf(held) >= MIN_ROOM_AUDIO_MS) return waited ? [...held] : withoutLongSilence(held);
  if (!held.some((f) => f.rms > STILL)) return [];
  let quietest = Infinity;
  let loudest = 0;
  const end = held.findIndex((f) => {
    quietest = Math.min(quietest, Math.max(f.rms, STILL));
    loudest = Math.max(loudest, f.rms);
    return loudest > quietest * STEADY || loudest > MAYBE_SPEECH;
  });
  if (end < 0) return null;
  if (lengthOf(held.slice(0, end)) < MIN_STEADY_MS) return [...held];
  const level = held.slice(0, end).reduce((sum, f) => sum + Math.max(f.rms, STILL), 0) / end;
  let after = 0;
  for (let i = end; i < held.length && after < AROUND_SPEECH_MS; i++) {
    if (held[i].rms >= level * MUCH_LOUDER) return held.slice(startAround(held, end));
    after += msOf(held[i]);
  }
  return after < AROUND_SPEECH_MS ? null : [...held];
}

/** The first frame of what is kept before the one at `at`. */
function startAround(held: readonly HeldFrame[], at: number): number {
  let from = at;
  for (let ms = 0; from > 0 && ms < AROUND_SPEECH_MS; from--) ms += msOf(held[from - 1]);
  return from;
}

/** `held` without its long silences: for one long enough to tell the room. */
function withoutLongSilence(held: readonly HeldFrame[]): HeldFrame[] {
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
