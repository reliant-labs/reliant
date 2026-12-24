// Copyright (c) 2026 Reliant Labs

/**
 * Who has the turn, as a shape: open rings while it hears you, a filled disc
 * in halos while it speaks, three dots while it thinks. Each state has its own
 * shape, so it reads with no colour and no movement; the voice only makes it
 * breathe. Decorative: the state's word is beside it (CallScreen.tsx).
 */

import { useEffect, useRef, type CSSProperties } from "react";
import { MicOff, PhoneOff } from "lucide-react";
import { cn } from "../../lib/utils";
import { BrandMark } from "../icons/BrandMark";
import { keepsWhatIsSaid } from "./callParts";
import { callActive, callLevel, type VoiceCallState } from "./voiceCallStore";

export type RingState = "connecting" | "listening" | "thinking" | "speaking" | "muted" | "over";

/** The same order as the words (callParts.tsx callStatusLabel), so shape and word never disagree. */
export function ringState(s: Pick<VoiceCallState, "phase" | "voice">): RingState {
  if (!callActive(s.phase)) return "over";
  // It hears the person already (or is muted), and says it is connecting in words.
  if (keepsWhatIsSaid(s)) return s.voice.muted ? "muted" : "listening";
  if (s.phase !== "live") return "connecting";
  if (s.voice.agentSpeaking) return "speaking";
  if (s.voice.agentThinking) return "thinking";
  return s.voice.muted ? "muted" : "listening";
}

/** The level drawn when nothing may move. */
const STILL = 0.6;

const BARS = [0.45, 0.8, 1, 0.65, 0.35];

/**
 * Everything inside is in em of `size`, so a new size glides on one property.
 * The level goes straight to the DOM each frame: it never re-renders the page.
 */
export function CallRings({ state, size, level = callLevel }: { state: RingState; size: number; level?: () => number }) {
  const ref = useRef<HTMLDivElement>(null);
  const read = useRef(level);
  read.current = level;
  const voice = state === "listening" || state === "speaking";
  useEffect(() => {
    const el = ref.current;
    if (!el || !voice) return;
    const still = window.matchMedia?.("(prefers-reduced-motion: reduce)").matches;
    el.style.setProperty("--level", String(still ? STILL : 0));
    if (still) return;
    let shown = 0;
    let frame = 0;
    const tick = () => {
      // Speech sits around 0.02 to 0.2 RMS; the root spreads the quiet end out.
      const now = Math.min(1, Math.sqrt(read.current()) * 2);
      shown += (now - shown) * (now > shown ? 0.4 : 0.1);
      el.style.setProperty("--level", shown.toFixed(3));
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, [voice, state]);

  const small = size < 100;
  const disc = small ? 0.62 : 0.44;
  const circle = (d: number): CSSProperties => ({ width: `${d}em`, height: `${d}em` });
  const swell = (rest: number, more: number): string => `scale(calc(${rest} + var(--level, 0) * ${more}))`;
  return (
    <div
      ref={ref}
      aria-hidden
      data-testid="call-rings"
      data-state={state}
      className="relative grid shrink-0 place-items-center leading-none transition-[font-size] duration-300 motion-reduce:transition-none"
      style={{ ...circle(1), fontSize: size }}
    >
      {state === "connecting" && <span className="absolute rounded-full border-2 border-dashed border-muted-foreground/70 motion-safe:animate-[spin_9s_linear_infinite]" style={circle(small ? 0.92 : 0.74)} />}
      {state === "listening" &&
        (small ? [0.92] : [0.6, 0.78, 0.98]).map((d, i) => (
          <span key={d} className="absolute rounded-full border-2 border-info" style={{ ...circle(d), opacity: [1, 0.6, 0.32][i], transform: swell(0.88 - i * 0.04, 0.12 + i * 0.04) }} />
        ))}
      {state === "speaking" &&
        (small ? [0.94] : [0.7, 0.96]).map((d, i) => (
          <span key={d} className="absolute rounded-full bg-info" style={{ ...circle(d), opacity: [0.22, 0.12][i], transform: swell(0.76, 0.24) }} />
        ))}
      {state === "thinking" && <span className="absolute rounded-full border-2 border-border" style={circle(disc * 1.38)} />}
      <span
        className={cn(
          "relative grid place-items-center rounded-full border",
          state === "speaking" ? "border-info bg-info text-background" : state === "muted" || state === "over" ? "border-border bg-background text-muted-foreground" : "border-border bg-card text-foreground",
        )}
        style={circle(disc)}
      >
        {state === "speaking" ? (
          <span className="flex items-center justify-between" style={{ width: `${disc * 0.45}em`, height: `${disc * 0.42}em` }}>
            {BARS.map((b, i) => (
              <span key={i} className="w-[12%] rounded-full bg-current" style={{ height: `calc(${b * 100}% * (0.3 + var(--level, 0) * 0.7))` }} />
            ))}
          </span>
        ) : state === "thinking" ? (
          <span className="flex items-center justify-between" style={{ width: `${disc * 0.5}em` }}>
            {[0, 1, 2].map((i) => (
              <span key={i} className="rounded-full bg-foreground motion-safe:animate-pulse" style={{ ...circle(disc * 0.11), animationDelay: `${i * 220}ms` }} />
            ))}
          </span>
        ) : state === "muted" ? (
          <MicOff style={circle(disc * 0.42)} strokeWidth={1.75} />
        ) : state === "over" ? (
          <PhoneOff style={circle(disc * 0.42)} strokeWidth={1.75} />
        ) : (
          <span className="grid place-items-center" style={circle(disc * 0.5)}>
            <BrandMark className="size-full" />
          </span>
        )}
      </span>
    </div>
  );
}
