// Copyright (c) 2026 Reliant Labs

/**
 * The call's own page: the chat it is in, with the call beside it. The rings
 * and the state's word take the left half (a wide window) or the top (a narrow
 * one, a phone), and the chat's own timeline, approvals and composer go on
 * beside or under them, so nothing that needs the person has a second home.
 * ChatPresenter puts these parts around its own; the spoken lines are drawn by
 * CallLine. A phone keeps the text box behind Keyboard, and the rings make
 * room as the words need it.
 *
 * On any other page AwayCallBar stands in, and in a sub-agent's thread the
 * composer's own call bar.
 */

import { useCallback, useEffect, useLayoutEffect, useRef, useState, type FocusEvent, type ReactNode } from "react";
import { flushSync } from "react-dom";
import { Keyboard, Mic, MicOff, PhoneOff } from "lucide-react";
import { toast } from "sonner";
import { StreamingState, MessageRole } from "../../gen/reliant/v1/chat_pb";
import { usePendingApprovals } from "../../hooks/approval-queries";
import { answerQuestion, usePendingQuestions, type QuestionInfo } from "../../hooks/question-queries";
import { hasOpenEscapeLayer } from "../../hooks/useEscapeLayer";
import { useSurface } from "../../lib/surfaceContext";
import { cn } from "../../lib/utils";
import { useShortcutLabel } from "../../store/shortcutsStore";
import { askUserQuestionItems, isTaskAskUserMetadata } from "../Chat/askUserUtils";
import { COMPOSER_ROUND_BUTTON } from "../Chat/composerControl";
import { QuestionPrompt, type QuestionAnswer } from "../Chat/QuestionPrompt";
import { TaskPrompt } from "../Chat/TaskPrompt";
import { CallRings, ringState } from "./CallRings";
import { SHARED_TITLE, useCallFacts } from "./callFacts";
import { CallControls, CallProblemNotice, DismissCall, RetrySaving, callStatusLabel, keepsWhatIsSaid, problemOf, useCallClock } from "./callParts";
import { useLiveTurns } from "./liveTranscript";
import { VoiceMicButton } from "./VoiceMicButton";
import { callActive, useVoiceCallStore } from "./voiceCallStore";

/** Below this the rings go over the words, not beside them. */
const WIDE_FROM_PX = 840;

/** On a screen shorter than this, a card leaves no room for a row of buttons: they join the slim row. */
const SHORT_PX = 720;

/** The phone's text box: away, being typed in, or left open because something is in it. */
type Box = "hidden" | "typing" | "kept";

/**
 * What the chat page needs to lay itself out as the call screen. `possible`:
 * the chat's own thread and composer are on screen.
 */
export function useCallScreen({ chatId, possible, lines, composerAsks, questionOf }: {
  chatId: string | null;
  possible: boolean;
  /** How many rows the timeline has: the words need that much room. */
  lines: number;
  /** The composer shows a question of this thread. */
  composerAsks: boolean;
  /** The question the composer shows, if any: the others are the screen's (CallQuestions). */
  questionOf?: string;
}) {
  const here = useVoiceCallStore((s) => s.phase !== "idle" && s.chatId !== null && s.chatId === chatId);
  const on = useVoiceCallStore((s) => callActive(s.phase));
  const hears = useVoiceCallStore((s) => s.phase === "live" || keepsWhatIsSaid(s));
  const shown = here && possible;
  const phone = useSurface() === "mobile";

  const [area, areaRef] = useState<HTMLElement | null>(null);
  const [room, setRoom] = useState({ width: 0, height: 0 });
  useLayoutEffect(() => {
    if (!area || !shown) return;
    const read = () => setRoom((was) => (was.width === area.clientWidth && was.height === area.clientHeight ? was : { width: area.clientWidth, height: area.clientHeight }));
    read();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(read);
    observer.observe(area);
    return () => observer.disconnect();
  }, [area, shown]);

  const approvals = usePendingApprovals(shown ? (chatId ?? undefined) : undefined).data?.approvals.length ?? 0;
  const questions = usePendingQuestions(shown ? (chatId ?? undefined) : undefined).data?.questions.filter((q) => q.questionId !== questionOf) ?? [];
  const asks = approvals > 0 || questions.length > 0 || composerAsks;

  // ── The phone's text box ──
  const composer = useRef<HTMLDivElement>(null);
  const [box, setBox] = useState<Box>("hidden");
  const settle = useCallback(() => {
    const el = composer.current;
    if (!el || el.contains(document.activeElement) || hasOpenEscapeLayer()) return;
    // What someone wrote or attached never goes out of sight.
    const holds = !!el.querySelector("textarea")?.value || !!el.querySelector('[data-testid="composer-chips"]');
    setBox(holds ? "kept" : "hidden");
  }, []);
  useLayoutEffect(() => {
    if (shown && on && phone) settle();
  }, [shown, on, phone, settle]);
  const leaving = useRef<ReturnType<typeof setTimeout>>(undefined);
  useEffect(() => () => clearTimeout(leaving.current), []);
  const tucksBox = shown && on && phone;
  const typing = tucksBox && box === "typing";

  const wide = !phone && room.width >= WIDE_FROM_PX;
  const slim = !wide && on && (asks || typing);
  const buttonsInRow = slim && (typing || room.height < SHORT_PX);
  const cap = room.height * 0.36;
  const size = wide ? Math.min(330, room.height * 0.42) : slim ? 56 : Math.min(cap || 200, lines === 0 ? 270 : lines <= 3 ? 200 : 128);
  // Over, it only says so; on a short screen the words need the room.
  const endedSize = Math.min(size, !wide && room.height < SHORT_PX ? 72 : 200);

  return {
    shown,
    on: shown && on,
    wide: shown && wide,
    phone,
    slim,
    buttonsInRow,
    size: on ? size : endedSize,
    hears,
    areaRef,
    /** Room kept under the newest line, so that on a wide window it is level with the rings. */
    under: shown && wide && !asks ? Math.round(room.height * 0.24) : 0,
    questions: shown ? questions : [],
    /** With the keyboard up there is no room for a card: one row says what waits. */
    cardsAway: typing && asks && !composerAsks,
    needsApproval: approvals > 0,
    typing,
    showCards: () => {
      (document.activeElement as HTMLElement | null)?.blur();
      settle();
    },
    openBox: () => {
      // At once, inside the tap: a phone opens its keyboard only then.
      flushSync(() => setBox("typing"));
      window.dispatchEvent(new CustomEvent("focus-chat-input"));
    },
    composerProps: {
      ref: composer,
      className: cn("flex-shrink-0", tucksBox && box === "hidden" && !composerAsks && "hidden"),
      onFocus: () => {
        clearTimeout(leaving.current);
        if (tucksBox) setBox("typing");
      },
      // Later: the tap that took the focus may be the box's own + or Send.
      onBlur: (e: FocusEvent) => {
        if (!tucksBox || e.currentTarget.contains(e.relatedTarget)) return;
        clearTimeout(leaving.current);
        leaving.current = setTimeout(settle, 250);
      },
    },
  };
}

export type CallScreenLayout = ReturnType<typeof useCallScreen>;

/** The rings, the state in words and the clock; on a wide window the buttons too. */
export function CallStage({ layout, projectId }: { layout: CallScreenLayout; projectId?: string | null }) {
  const s = useVoiceCallStore();
  const clock = useCallClock(s);
  const { shared, notes } = useCallFacts(s);
  const { wide, slim, size, on } = layout;
  const problem = on ? null : problemOf(s);
  const large = !slim && size > 180;
  const facts = (
    <>
      {on && shared && (
        <span className="shrink-0 rounded-md bg-foreground/5 px-1.5 py-0.5 text-meta text-muted-foreground" title={SHARED_TITLE} data-testid="voice-call-shared">
          Shared
        </span>
      )}
      {notes.length > 0 && (
        <div className={cn("flex flex-wrap items-center gap-x-3 gap-y-1", slim ? "basis-full" : "max-w-sm justify-center text-center")}>
          <p className="text-ui text-warning-ink">{notes.join(" ")}</p>
          <RetrySaving s={s} />
        </div>
      )}
    </>
  );
  const state = (
    <>
      {/* "Connecting…" and the like wrap rather than being cut. */}
      <span role="status" className={cn("text-foreground", large ? "text-title" : "text-section")} data-testid="voice-call-status">
        {callStatusLabel(s)}
      </span>
      {/* Its line is there before it is, so nothing moves when the call goes live. */}
      <span className={cn("tabular-nums text-muted-foreground", large ? "text-copy" : "text-ui")} data-testid={clock?.remaining ? "voice-remaining" : "voice-elapsed"}>
        {clock?.text ?? (slim ? "" : "\u00a0")}
      </span>
    </>
  );
  return (
    <section
      aria-label="Phone call"
      data-testid="call-screen"
      data-layout={wide ? "wide" : slim ? "slim" : "stacked"}
      className={cn("shrink-0", wide ? "flex min-w-0 basis-1/2 flex-col items-center px-8 pb-8" : "pt-[var(--chat-top-inset,0px)]")}
    >
      <Announcer chatId={s.chatId} />
      {slim ? (
        <div data-guide-clear={layout.buttonsInRow || undefined} className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-[var(--chat-gutter)] py-1.5">
          <CallRings state={ringState(s)} size={size} />
          <span className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2">{state}</span>
          {facts}
          {layout.buttonsInRow && (
            <span className="flex shrink-0 items-center gap-1">
              {layout.phone && !layout.typing && (
                <button type="button" aria-label="Keyboard" onClick={layout.openBox} data-testid="call-keyboard" className={cn(COMPOSER_ROUND_BUTTON, "text-muted-foreground hover:bg-foreground/5 hover:text-foreground")}>
                  <Keyboard className="h-4 w-4" aria-hidden />
                </button>
              )}
              <CallControls s={s} escape />
            </span>
          )}
        </div>
      ) : (
        <div className={cn("flex flex-col items-center gap-1", wide ? "min-h-0 flex-1 justify-center" : on ? "px-4 pb-2" : "px-4 pb-5")}>
          <CallRings state={ringState(s)} size={size} />
          <span className={cn("flex flex-col items-center text-center", wide && "mt-4")}>{state}</span>
          {facts}
          {!on && (
            <div className="mt-2 flex w-full max-w-sm flex-col items-center gap-3">
              {problem ? (
                <div className="flex w-full items-start gap-1 rounded-xl border border-border bg-card p-3 text-left">
                  <CallProblemNotice s={s} problem={problem} />
                  <DismissCall s={s} />
                </div>
              ) : (
                <VoiceMicButton chatId={s.chatId} projectId={projectId} projectName={s.projectName} labelled />
              )}
            </div>
          )}
        </div>
      )}
      {wide && on && <CallButtons layout={layout} />}
    </section>
  );
}

const PILL =
  "flex h-12 shrink-0 items-center justify-center gap-2 rounded-full border px-5 text-ui font-medium transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-background [&_svg]:size-5";

/** Mute and Hang up; on a phone, round ones under the thumb, with Keyboard. What floats over the page stays above those (Onboarding/guideClearance.ts). */
export function CallButtons({ layout }: { layout: CallScreenLayout }) {
  const muted = useVoiceCallStore((s) => s.voice.muted);
  const setMuted = useVoiceCallStore((s) => s.setMuted);
  const hangUp = useVoiceCallStore((s) => s.hangUp);
  // Empty when the person unbound it.
  const key = useShortcutLabel("hangUp");
  const mute = { "aria-pressed": muted, onClick: () => setMuted(!muted), "data-testid": "voice-mute" };
  const end = { onClick: () => void hangUp(), "data-testid": "voice-hang-up" };
  if (layout.phone) {
    return (
      <div data-guide-clear className="flex shrink-0 justify-center gap-5 pb-5 pt-3">
        <Round {...mute} label={muted ? "Unmute" : "Mute"} on={muted} icon={muted ? <MicOff /> : <Mic />} />
        <Round label="Keyboard" icon={<Keyboard />} onClick={layout.openBox} data-testid="call-keyboard" />
        <Round {...end} label="Hang up" danger icon={<PhoneOff />} />
      </div>
    );
  }
  return (
    <div className={cn("flex shrink-0 justify-center gap-3", !layout.wide && "pb-4 pt-2")}>
      <button type="button" {...mute} className={cn(PILL, muted ? "border-foreground bg-foreground text-background" : "border-border bg-card text-foreground hover:bg-foreground/5")}>
        {muted ? <MicOff aria-hidden /> : <Mic aria-hidden />}
        {muted ? "Unmute" : "Mute"}
      </button>
      <button type="button" {...end} className={cn(PILL, "border-destructive bg-destructive text-destructive-foreground hover:bg-destructive/90")}>
        <PhoneOff aria-hidden />
        Hang up
        {key && <kbd className="ml-1 rounded-md border border-current px-1.5 font-sans text-meta font-normal" aria-hidden>{key}</kbd>}
      </button>
    </div>
  );
}

function Round({ label, icon, on = false, danger = false, ...button }: { label: string; icon: ReactNode; on?: boolean; danger?: boolean; onClick: () => void; "aria-pressed"?: boolean; "data-testid": string }) {
  return (
    <button type="button" {...button} className="group flex w-20 flex-col items-center gap-1.5 text-meta text-foreground focus:outline-none">
      <span
        aria-hidden
        className={cn(
          "grid size-[60px] place-items-center rounded-full border transition-colors group-focus-visible:ring-2 group-focus-visible:ring-ring group-focus-visible:ring-offset-2 group-focus-visible:ring-offset-background [&_svg]:size-6",
          danger ? "border-destructive bg-destructive text-destructive-foreground" : on ? "border-foreground bg-foreground text-background" : "border-border bg-card group-active:bg-foreground/5",
        )}
      >
        {icon}
      </span>
      {label}
    </button>
  );
}

/** Before anything was said. */
export function CallEmpty({ layout }: { layout: CallScreenLayout }) {
  const muted = useVoiceCallStore((s) => s.voice.muted);
  if (!layout.on) return null;
  return (
    <p className={cn("flex h-full px-[var(--chat-gutter)] text-muted-foreground", layout.wide ? "items-center text-xl" : "items-end justify-center pb-[calc(var(--chat-bottom-inset,0px)+1.5rem)] text-center text-copy")} data-testid="call-empty">
      {/* Not before it hears the person: what is said until then is lost. */}
      {layout.hears && !muted ? "Start talking. What you say appears here." : "What you say appears here."}
    </p>
  );
}

/**
 * A sub-agent's questions, answered here rather than in its thread: during a
 * call the voice says there is one, and it must be on screen.
 */
export function CallQuestions({ layout, chatId }: { layout: CallScreenLayout; chatId: string }) {
  if (layout.cardsAway || layout.questions.length === 0) return null;
  return (
    // One budget for every question; approvals and the composer need room too.
    <div data-testid="call-questions" role="region" aria-label="Pending questions" tabIndex={0} className={cn("min-h-0 overflow-y-auto", layout.needsApproval ? "max-h-[30dvh]" : "max-h-[45dvh]")}>
      {layout.questions.map((q) => <CallQuestion key={q.questionId} question={q} chatId={chatId} />)}
    </div>
  );
}

function CallQuestion({ question: q, chatId }: { question: QuestionInfo; chatId: string }) {
  // Both forms lock after submit; remount only the failed form to allow a retry.
  const [attempt, setAttempt] = useState(0);
  const items = askUserQuestionItems(q.metadata);
  if (!items) return null;
  const task = isTaskAskUserMetadata(q.metadata);
  const onSubmit = (answer: { answers: QuestionAnswer[] }) =>
    void answerQuestion(chatId, q.questionId, answer).catch((err: unknown) => {
      toast.error("Could not send your answer", { description: err instanceof Error ? err.message : String(err) });
      setAttempt((n) => n + 1);
    });
  return (
    <section aria-label={task ? "To do for you" : "Question for you"} data-testid="call-question" className="mx-[var(--chat-gutter)] mb-2 rounded-xl border border-border bg-background p-4">
      <p className="mb-2 flex items-center gap-2 text-meta text-muted-foreground">
        <span className="size-2 rounded-full bg-warning" aria-hidden />
        {task ? "To do for you" : "An agent has a question"}
      </p>
      {task ? <TaskPrompt key={attempt} tasks={items.map((i) => i.question)} onSubmit={onSubmit} /> : <QuestionPrompt key={attempt} inline questions={items} onSubmit={onSubmit} />}
    </section>
  );
}

/** What waits, in one row, while the phone's keyboard leaves no room for its card. */
export function CallCardsAway({ layout }: { layout: CallScreenLayout }) {
  return (
    <div className="flex min-h-[48px] shrink-0 items-center gap-2 px-[var(--chat-gutter)] text-ui text-foreground" data-testid="call-cards-away">
      <span className="size-2 rounded-full bg-warning" aria-hidden />
      {layout.needsApproval ? "Needs your approval" : "An agent has a question"}
      <button type="button" onClick={layout.showCards} className="ml-auto min-h-[44px] rounded-md px-3 font-medium text-primary-ink focus:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        Show
      </button>
    </div>
  );
}

/** How many finished lines the announcer holds: only the ones added are read. */
const ANNOUNCED = 5;

/** Reads each line to a screen reader once, when it is finished: never word by word, never the lines before it. */
function Announcer({ chatId }: { chatId: string | null }) {
  const done = useLiveTurns(chatId).filter((m) => m.streamingState === StreamingState.COMPLETE).slice(-ANNOUNCED);
  return (
    <div role="log" aria-live="polite" aria-relevant="additions" className="sr-only" data-testid="call-announcer">
      {done.map((m) => (
        <p key={m.id}>
          {m.role === MessageRole.USER ? "You: " : "Reliant: "}
          {m.contentBlocks[0]?.content}
        </p>
      ))}
    </div>
  );
}
