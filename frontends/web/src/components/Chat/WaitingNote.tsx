// Copyright (c) 2026 Reliant Labs

/**
 * The composer's band while the chat waits on a condition its agent set
 * (wait_for): "Waiting for PR #5180 to merge · times out in 23h · Cancel".
 * The agent's turn is over and the run may have ended, so without this line
 * a chat parked for days reads as finished. A wait needs nothing from the
 * person, so it is a calm status, never an alert; Cancel ends it without
 * resuming the chat (the person is here and can write to the agent).
 *
 * Several waits read "Waiting on 2 conditions", and the line opens to one row
 * each. A wait whose checks are impaired adds "Reconnect GitHub to keep
 * checking". A decided wait whose result is still on its way says
 * "resuming the chat…" until the message lands.
 *
 * Renders nothing when WaitService does not answer (hooks/wait-queries): the
 * wait_for card in the transcript still says what the chat waits for.
 */

import { useState } from "react";
import { ChevronDown } from "lucide-react";

import Status from "../forge-ui/status";
import { useCancelWait } from "@/hooks/wait-service-hooks_gen";
import { activeWaits, useChatWaits } from "@/hooks/wait-queries";
import { cn } from "@/lib/utils";
import { deadlineLine, waitHeadline, type WaitView } from "@/lib/waits";
import { StatusBandColumn, useStatusSlotSummary } from "./ComposerStatusSlot";
import { WaitDegradedLine, useWaitClock } from "./WaitForCard";

/** The band's one-line summary (also the collapsed status slot's line). */
export function waitingSummary(waits: readonly WaitView[]): string | null {
  if (waits.length === 0) return null;
  if (waits.length === 1) {
    const wait = waits[0];
    return wait.phase === "delivering" ? "Wait resolved — resuming the chat" : waitHeadline(wait);
  }
  return `Waiting on ${waits.length} conditions`;
}

function WaitRow({ wait, now }: { wait: WaitView; now: number }) {
  const cancel = useCancelWait();
  const delivering = wait.phase === "delivering";
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1" data-testid="waiting-note-row" data-wait-id={wait.id}>
      <Status tone="neutral" pulse={!delivering} size="sm" />
      <span className="min-w-0 text-foreground">{delivering ? "Wait resolved" : waitHeadline(wait)}</span>
      <span className="tabular-nums text-muted-foreground" data-testid="waiting-note-deadline">
        · {delivering ? "resuming the chat…" : deadlineLine(wait, now)}
      </span>
      {wait.phase === "open" && (
        <button
          type="button"
          onClick={() => cancel.mutate({ waitId: wait.id, reason: "Cancelled from the chat" })}
          disabled={cancel.isPending}
          className="font-medium text-muted-foreground hover:text-foreground hover:underline disabled:no-underline disabled:opacity-60"
        >
          {cancel.isPending ? "Cancelling…" : "Cancel"}
        </button>
      )}
      {wait.phase === "open" && wait.degraded && <WaitDegradedLine degraded={wait.degraded} compact />}
      {cancel.isError && (
        <span role="alert" className="text-destructive-ink">
          Couldn&apos;t cancel — try again.
        </span>
      )}
    </div>
  );
}

export function WaitingNote({ chatId }: { chatId: string }) {
  const { waits, available } = useChatWaits(chatId);
  const active = available ? activeWaits(waits) : [];
  const summary = waitingSummary(active);
  const degraded = active.some((w) => w.phase === "open" && w.degraded);
  useStatusSlotSummary(summary ? { label: summary, tone: degraded ? "warning" : "info" } : null);
  const now = useWaitClock();
  const [open, setOpen] = useState(false);

  if (!summary) return null;

  return (
    <StatusBandColumn
      data-testid="waiting-note"
      className="forge-ui flex flex-col gap-1 text-xs text-muted-foreground"
    >
      {active.length === 1 ? (
        <div role="status" aria-live="polite">
          <WaitRow wait={active[0]} now={now} />
        </div>
      ) : (
        <>
          <button
            type="button"
            onClick={() => setOpen((v) => !v)}
            aria-expanded={open}
            className="flex items-center gap-2 self-start rounded-md text-left hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <Status tone={degraded ? "warning" : "neutral"} pulse size="sm" />
            <span className="text-foreground">{summary}</span>
            <ChevronDown className={cn("h-3.5 w-3.5 transition-transform", open && "rotate-180")} aria-hidden="true" />
          </button>
          {open && (
            <div className="flex flex-col gap-1 pl-4" role="list">
              {active.map((wait) => (
                <div role="listitem" key={wait.id}>
                  <WaitRow wait={wait} now={now} />
                </div>
              ))}
            </div>
          )}
        </>
      )}
    </StatusBandColumn>
  );
}
