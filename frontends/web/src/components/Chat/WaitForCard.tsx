// Copyright (c) 2026 Reliant Labs

/**
 * A wait_for call, in the transcript: the agent parked this chat on a
 * condition and resumes it, in this chat, when the condition holds or at the
 * deadline (design: wait_for §7, "Web UI").
 *
 * The card says, in plain words, what the chat waits for, how long until it
 * times out, where the wait is and — while it is open — offers Cancel. Each
 * condition carries a tick once it holds as last checked, which matters in
 * `all` mode where they are met one by one.
 *
 * The stored wait (WaitService, hooks/wait-queries) is the authority. Until
 * it answers — a server that does not serve WaitService yet, a viewer, a
 * failed read — the card shows what the transcript has: the call's input and
 * result. It never shows an error for that, and offers no Cancel, since the
 * cancel would be refused the same way.
 *
 * A refused call (the tool's error result) gets no card: its tool row shows
 * the error. Once decided, the card collapses to one line, like an answered
 * question; a click opens it again.
 */

import { memo, useEffect, useId, useState } from "react";
import { AlertTriangle, CheckCircle2, ChevronDown, ChevronRight, Circle, CircleSlash, Hourglass, TimerOff, XCircle } from "lucide-react";

import { useCancelWait } from "@/hooks/wait-service-hooks_gen";
import { useChatWaits } from "@/hooks/wait-queries";
import { connectGitHub } from "@/lib/github-connect";
import { cn } from "@/lib/utils";
import {
  cancelledByLine,
  conditionLabel,
  deadlineLine,
  degradedCopy,
  degradedNeedsGitHub,
  formatMoment,
  waitFromToolCall,
  waitHeadline,
  type WaitView,
} from "@/lib/waits";

interface WaitForCardProps {
  chatId?: string;
  /** The wait_for call; its stored wait carries the same id. */
  toolCallId: string;
  /** The call's input: the conditions, mode, timeout and note. */
  input: unknown;
  /** The call's result content; undefined while the call runs. */
  result?: string;
}

/** Ticks so the countdown moves. Minutes are its finest unit. */
export function useWaitClock(intervalMs = 15_000): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), intervalMs);
    return () => clearInterval(timer);
  }, [intervalMs]);
  return now;
}

/** One line on where a decided wait ended. */
export function waitOutcomeLine(wait: WaitView): string {
  switch (wait.phase) {
    case "met":
      if (!wait.live) return "Already satisfied — the agent carried on";
      return wait.resolvedAt ? `Condition met ${formatMoment(wait.resolvedAt)}` : "Condition met";
    case "timed_out":
      return wait.deadline ? `Timed out ${formatMoment(wait.deadline)}` : "Timed out";
    case "cancelled":
      return wait.reason ? `${cancelledByLine(wait.cancelledBy)}: ${wait.reason}` : cancelledByLine(wait.cancelledBy);
    case "failed":
      return wait.reason ? `Could not be checked: ${wait.reason}` : "Could not be checked";
    case "delivering":
      return wait.outcome === "timed_out" ? "Timed out — resuming the chat…" : "Condition met — resuming the chat…";
    default:
      return "";
  }
}

function PhaseIcon({ wait, className }: { wait: WaitView; className?: string }) {
  const base = cn("h-4 w-4 flex-shrink-0", className);
  switch (wait.phase) {
    case "met":
      return <CheckCircle2 className={cn(base, "text-success-ink")} aria-hidden="true" />;
    case "delivering":
      return wait.outcome === "timed_out" ? (
        <TimerOff className={cn(base, "text-muted-foreground")} aria-hidden="true" />
      ) : (
        <CheckCircle2 className={cn(base, "text-success-ink")} aria-hidden="true" />
      );
    case "timed_out":
      return <TimerOff className={cn(base, "text-muted-foreground")} aria-hidden="true" />;
    case "cancelled":
      return <CircleSlash className={cn(base, "text-muted-foreground")} aria-hidden="true" />;
    case "failed":
      return <XCircle className={cn(base, "text-destructive-ink")} aria-hidden="true" />;
    default:
      return <Hourglass className={cn(base, "text-muted-foreground")} aria-hidden="true" />;
  }
}

/** The conditions, one per line, ticked once each holds (stored wait only). */
export function WaitConditionList({ wait }: { wait: WaitView }) {
  if (wait.conditions.length === 0) return null;
  return (
    <div className="mt-3">
      {wait.conditions.length > 1 && (
        <p className="mb-1 text-meta text-muted-foreground">
          {wait.mode === "all" ? "Resumes when all of these hold:" : "Resumes when any of these holds:"}
        </p>
      )}
      <ul className="space-y-1" data-testid="wait-conditions">
        {wait.conditions.map((condition, i) => {
          const met = wait.met?.[i] === true;
          return (
            <li key={i} className="flex items-start gap-2 text-ui text-foreground" data-met={met ? "true" : "false"}>
              {met ? (
                <CheckCircle2 className="mt-0.5 h-3.5 w-3.5 flex-shrink-0 text-success-ink" aria-label="holds" />
              ) : (
                <Circle className="mt-0.5 h-3.5 w-3.5 flex-shrink-0 text-muted-foreground" aria-hidden="true" />
              )}
              <span className="min-w-0 break-words">{conditionLabel(condition)}</span>
            </li>
          );
        })}
      </ul>
    </div>
  );
}

/** "Reconnect GitHub to keep checking", with the button that does it. */
export function WaitDegradedLine({ degraded, compact = false }: { degraded: string; compact?: boolean }) {
  const [error, setError] = useState<string | null>(null);
  const [connecting, setConnecting] = useState(false);
  if (!degraded) return null;
  const reconnect = async () => {
    setConnecting(true);
    setError(null);
    const outcome = await connectGitHub();
    setConnecting(false);
    if (outcome.kind === "error") setError(outcome.message);
  };
  return (
    <span
      className={cn("inline-flex flex-wrap items-center gap-x-2 gap-y-1 text-warning-ink", compact ? "text-xs" : "text-ui")}
      data-testid="wait-degraded"
    >
      <AlertTriangle className="h-3.5 w-3.5 flex-shrink-0" aria-hidden="true" />
      {degradedNeedsGitHub(degraded) ? (
        // The copy is the action: one control, not a sentence and a button
        // saying the same thing.
        <button
          type="button"
          onClick={() => void reconnect()}
          disabled={connecting}
          className="font-medium underline-offset-2 hover:underline disabled:no-underline disabled:opacity-60"
        >
          {connecting ? "Connecting GitHub…" : degradedCopy(degraded)}
        </button>
      ) : (
        <span>{degradedCopy(degraded)}</span>
      )}
      {error && (
        <span role="alert" className="text-xs text-destructive-ink">
          {error}
        </span>
      )}
    </span>
  );
}

function WaitForCardComponent({ chatId, toolCallId, input, result }: WaitForCardProps) {
  const { waits, available } = useChatWaits(chatId);
  const stored = waits.find((w) => w.toolCallId === toolCallId);
  const wait: WaitView = stored ?? waitFromToolCall(toolCallId, input, result);
  const now = useWaitClock();
  const cancel = useCancelWait();
  const [expanded, setExpanded] = useState(false);
  const bodyId = useId();

  const open = wait.phase === "open" || wait.phase === "registering";
  const settled = !open;
  // Cancel only what the server says is open: a page without WaitService
  // would be refused.
  const canCancel = available && stored?.phase === "open";
  const headline = waitHeadline(wait);
  const outcome = waitOutcomeLine(wait);

  if (settled && !expanded) {
    return (
      <div data-testid="wait-for-card" data-phase={wait.phase} data-collapsed="true" className="min-w-0">
        <button
          type="button"
          aria-expanded={false}
          aria-controls={bodyId}
          onClick={() => setExpanded(true)}
          data-testid="wait-for-summary"
          className={cn(
            "-mx-1.5 flex min-h-7 w-[calc(100%+0.75rem)] items-center gap-2 rounded-md px-1.5 text-left text-ui touch:min-h-[44px]",
            "text-muted-foreground transition-colors hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
          )}
        >
          <PhaseIcon wait={wait} />
          <span className="min-w-0 flex-1 truncate">
            <span>{headline.replace(/^Waiting/, "Waited")}</span>
            <span aria-hidden="true" className="px-1.5 text-muted-foreground/60">
              →
            </span>
            <span className="sr-only">, </span>
            <span className="text-foreground">{outcome}</span>
          </span>
          <ChevronRight className="size-3.5 flex-shrink-0 opacity-70" aria-hidden="true" />
        </button>
      </div>
    );
  }

  const status =
    wait.phase === "registering"
      ? "Setting up the wait…"
      : open
        ? [deadlineLine(wait, now), "the chat resumes here when it holds"].filter(Boolean).join(" · ")
        : outcome;

  const header = (
    <>
      <PhaseIcon wait={wait} className="mt-0.5" />
      <div className="min-w-0 flex-1">
        <p className="text-ui font-medium text-foreground" data-testid="wait-for-headline">
          {settled ? headline.replace(/^Waiting/, "Waited") : headline}
        </p>
        <p className="mt-0.5 text-meta text-muted-foreground tabular-nums" data-testid="wait-for-status">
          {status}
        </p>
      </div>
    </>
  );

  return (
    <div
      data-testid="wait-for-card"
      data-phase={wait.phase}
      data-collapsed={settled ? "false" : undefined}
      className="w-full rounded-xl border border-border bg-background p-4 break-words sm:p-5"
    >
      {settled ? (
        <button
          type="button"
          aria-expanded={true}
          aria-controls={bodyId}
          onClick={() => setExpanded(false)}
          className="-mx-1 flex min-h-[44px] w-[calc(100%+0.5rem)] items-start gap-2.5 rounded-md px-1 text-left focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {header}
          <ChevronDown className="mt-0.5 h-4 w-4 flex-shrink-0 text-muted-foreground" aria-hidden="true" />
        </button>
      ) : (
        <div className="flex items-start gap-2.5">
          {header}
          {canCancel && stored && (
            <button
              type="button"
              onClick={() => cancel.mutate({ waitId: stored.id, reason: "Cancelled from the chat" })}
              disabled={cancel.isPending}
              className="min-h-11 flex-shrink-0 rounded-md border border-border px-3 text-ui font-medium text-foreground transition-colors hover:bg-foreground/5 disabled:opacity-60 pointer-fine:min-h-8"
            >
              {cancel.isPending ? "Cancelling…" : "Cancel"}
            </button>
          )}
        </div>
      )}

      <div id={bodyId}>
        <WaitConditionList wait={wait} />
        {wait.resumeNote && (
          <p className="mt-3 text-ui text-muted-foreground" data-testid="wait-for-note">
            <span className="text-foreground">Then: </span>
            {wait.resumeNote}
          </p>
        )}
        {open && wait.degraded && (
          <p className="mt-3">
            <WaitDegradedLine degraded={wait.degraded} />
          </p>
        )}
        {cancel.isError && (
          <p role="alert" className="mt-3 text-ui text-destructive-ink">
            Couldn&apos;t cancel the wait — try again.
          </p>
        )}
      </div>
    </div>
  );
}

export const WaitForCard = memo(WaitForCardComponent);
