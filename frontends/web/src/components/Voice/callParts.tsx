// Copyright (c) 2026 Reliant Labs

/**
 * What the composer's call bar and the away bar share: the call's state in a
 * word, its clock, its level meter, its controls, and what went wrong.
 */

import { useEffect, useRef, useState } from "react";
import { useNavigate } from "@tanstack/react-router";
import { Mic, MicOff, PhoneOff, X } from "lucide-react";
import Button from "../forge-ui/button";
import Tooltip from "../forge-ui/tooltip";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { isElectron } from "../../lib/constants";
import { mobileChatPath } from "@/lib/paths";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { resolveChat } from "../../hooks/chat-queries";
import { openChat } from "../../store/openChat";
import { useShortcutLabel } from "../../store/shortcutsStore";
import { callProblem, formatClock, remainingNearLimit, type CallProblem } from "./callProblem";
import { callActive, callLevel, useVoiceCallStore, type VoiceCallState } from "./voiceCallStore";

const isMac = () => typeof navigator !== "undefined" && /mac/i.test(navigator.platform || navigator.userAgent);

/** Not live yet, but the person can talk: what they say is kept until it is. */
export const keepsWhatIsSaid = (s: Pick<VoiceCallState, "phase" | "voice">) => (s.phase === "starting" || s.phase === "reconnecting") && s.voice.hearing;

/** Where the call is, in a word or a few. */
export function callStatusLabel(s: Pick<VoiceCallState, "phase" | "voice" | "saving">): string {
  // Not "Listening": the answer to what is said now waits for the connection.
  if (keepsWhatIsSaid(s)) return s.voice.muted ? "Muted" : s.phase === "starting" ? "Go ahead, connecting…" : "Go ahead, reconnecting…";
  if (s.phase === "starting") return "Connecting…";
  if (s.phase === "reconnecting") return "Reconnecting…";
  if (s.phase === "live") {
    if (s.voice.agentSpeaking) return "Speaking";
    if (s.voice.agentThinking) return "Thinking…";
    if (s.voice.muted) return "Muted";
    return "Listening";
  }
  if (s.phase === "ended") return s.saving ? "Saving the call…" : "Call ended";
  if (s.phase === "error") return "Call didn't start";
  return "";
}

/** How long the call has run, or what is left of it near the server's limit; null before it is live. */
export function useCallClock(s: Pick<VoiceCallState, "phase" | "voice">): { text: string; remaining: boolean } | null {
  const [now, setNow] = useState(() => Date.now());
  const running = s.phase === "live" || s.phase === "reconnecting";
  useEffect(() => {
    if (!running) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [running]);
  if (s.voice.liveAt === null) return null;
  if (!running) return s.voice.endedAt === null ? null : { text: formatClock((s.voice.endedAt - s.voice.liveAt) / 1000), remaining: false };
  const left = s.phase === "live" ? remainingNearLimit(s.voice, now) : null;
  if (left !== null) return { text: `${formatClock(left)} left`, remaining: true };
  return { text: formatClock((now - s.voice.liveAt) / 1000), remaining: false };
}

const BARS = [0.55, 1, 0.75, 0.4];
/** A silent bar: a dot as tall as it is wide. */
const SILENT = 0.2;

/**
 * Four bars that move with the voice being heard: the person's while they
 * talk, the agent's while it does. Heights are written straight to the DOM
 * each frame, so a level never re-renders the composer. Still under reduced
 * motion.
 */
export function LevelBars({ live, pulse, level: levelNow }: { live: boolean; pulse: boolean; level: () => number }) {
  const ref = useRef<HTMLSpanElement>(null);
  const read = useRef(levelNow);
  read.current = levelNow;
  useEffect(() => {
    const bars = ref.current ? (Array.from(ref.current.children) as HTMLElement[]) : [];
    const rest = () => bars.forEach((b) => (b.style.height = `${SILENT * 100}%`));
    rest();
    if (!live || window.matchMedia?.("(prefers-reduced-motion: reduce)").matches) return;
    let shown = 0;
    let frame = 0;
    const tick = (t: number) => {
      // Speech sits around 0.02 to 0.2 RMS; the root spreads the quiet end out.
      const level = Math.min(1, Math.sqrt(read.current()) * 2);
      shown += (level - shown) * (level > shown ? 0.5 : 0.15);
      bars.forEach((b, i) => {
        const sway = 0.8 + 0.2 * Math.sin(t / 110 + i * 1.7);
        b.style.height = `${((SILENT + (1 - SILENT) * shown * BARS[i] * sway) * 100).toFixed(1)}%`;
      });
      frame = requestAnimationFrame(tick);
    };
    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, [live]);
  return (
    <span ref={ref} aria-hidden className={cn("flex h-4 w-4 shrink-0 items-center justify-between", pulse && "animate-pulse")}>
      {BARS.map((_, i) => (
        <span key={i} className={cn("w-[3px] rounded-full", live ? "bg-info" : "bg-muted-foreground")} />
      ))}
    </span>
  );
}

/** Moves too while a call that is still connecting keeps what is said. */
export function LevelMeter({ s }: { s: Pick<VoiceCallState, "phase" | "voice"> }) {
  const open = s.phase === "live" || keepsWhatIsSaid(s);
  return <LevelBars live={open && !s.voice.muted} pulse={!open && callActive(s.phase)} level={callLevel} />;
}

/** Mute and Hang up; `escape`: here the shortcut hangs up too. */
export function CallControls({ s, escape }: { s: VoiceCallState; escape?: boolean }) {
  const { muted } = s.voice;
  const hangUpKey = useShortcutLabel("hangUp");
  const desktop = useSurface() !== "mobile";
  return (
    <div className="flex shrink-0 items-center gap-1">
      <Tooltip content={muted ? "Unmute" : "Mute"} side="top" delay={300} triggerClassName="inline-flex">
        <button
          type="button"
          onClick={() => s.setMuted(!muted)}
          aria-label={muted ? "Unmute" : "Mute"}
          aria-pressed={muted}
          data-testid="voice-mute"
          className={cn(COMPOSER_ROUND_BUTTON, muted ? "bg-foreground text-background hover:bg-foreground/85" : "text-muted-foreground hover:bg-foreground/5 hover:text-foreground")}
        >
          {muted ? <MicOff className="h-4 w-4" aria-hidden /> : <Mic className="h-4 w-4" aria-hidden />}
        </button>
      </Tooltip>
      <Tooltip content="Hang up" shortcut={escape && desktop && hangUpKey ? hangUpKey : undefined} side="top" delay={300} triggerClassName="inline-flex">
        <button
          type="button"
          onClick={() => void s.hangUp()}
          aria-label="Hang up"
          data-testid="voice-hang-up"
          className={cn(COMPOSER_ROUND_BUTTON, "bg-destructive text-destructive-foreground hover:bg-destructive/90")}
        >
          <PhoneOff className="h-4 w-4" aria-hidden />
        </button>
      </Tooltip>
    </div>
  );
}

/** The state in a word, and the clock. */
export function CallStatus({ s }: { s: VoiceCallState }) {
  const clock = useCallClock(s);
  return (
    // Wraps rather than cuts: on a narrow phone the clock goes under the words.
    <span className="flex min-w-0 flex-wrap items-baseline gap-x-2">
      <span role="status" className="min-w-0 text-ui font-medium text-foreground" data-testid="voice-call-status">
        {callStatusLabel(s)}
      </span>
      {clock && (
        <span className="shrink-0 text-meta tabular-nums text-muted-foreground" data-testid={clock.remaining ? "voice-remaining" : "voice-elapsed"}>
          {clock.text}
        </span>
      )}
    </span>
  );
}

/** What went wrong with the call, or null. */
export function problemOf(s: Pick<VoiceCallState, "voice">): CallProblem | null {
  return callProblem(s.voice, { electron: isElectron(), mac: isMac() });
}

/** What went wrong, and the one thing to do about it. */
export function CallProblemNotice({ s, problem }: { s: VoiceCallState; problem: CallProblem }) {
  return <ProblemNotice problem={problem} onRetry={() => void s.retry()} />;
}

export function ProblemNotice({ problem, onRetry }: { problem: CallProblem; onRetry: () => void }) {
  const navigate = useNavigate();
  const action = problem.action;
  return (
    <div className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-2" data-testid="voice-problem" role="alert">
      <div className="min-w-0 flex-1 basis-56">
        <p className="text-ui font-medium text-foreground">{problem.title}</p>
        {problem.detail && <p className="text-ui text-muted-foreground">{problem.detail}</p>}
      </div>
      {action && (
        <Button
          size="sm"
          variant="outline"
          className="touch:min-h-[44px]"
          data-testid="voice-problem-action"
          onClick={() => {
            if (action.kind === "retry") onRetry();
            else void navigate({ to: action.href });
          }}
        >
          {action.label}
        </Button>
      )}
    </div>
  );
}

/** Saves again what could not be saved, once the call is over. */
export function RetrySaving({ s }: { s: VoiceCallState }) {
  if (!s.saveError || callActive(s.phase)) return null;
  return (
    <Button size="sm" variant="outline" className="shrink-0 touch:min-h-[44px]" onClick={() => void s.retrySave()} disabled={s.saving}>
      Retry saving
    </Button>
  );
}

export function DismissCall({ s }: { s: VoiceCallState }) {
  return (
    <button
      type="button"
      onClick={s.dismiss}
      disabled={s.saving}
      aria-label="Dismiss"
      data-testid="voice-dismiss"
      className={cn(COMPOSER_ROUND_BUTTON, "text-muted-foreground hover:bg-foreground/5 hover:text-foreground disabled:opacity-50")}
    >
      <X className="h-4 w-4" aria-hidden />
    </button>
  );
}

/** Opens the call's chat, on the surface the person is on, if it is `wanted` still once it is read. */
export function useOpenCallChat(): (wanted?: () => boolean) => void {
  const mobile = useSurface() === "mobile";
  const navigate = useNavigate();
  return (wanted = () => true) => {
    const { chatId } = useVoiceCallStore.getState();
    if (!chatId || !wanted()) return;
    if (mobile) {
      void navigate({ to: mobileChatPath(chatId) });
      return;
    }
    void resolveChat(chatId).then((chat) => {
      if (chat && wanted()) void openChat(chat);
    });
  };
}
