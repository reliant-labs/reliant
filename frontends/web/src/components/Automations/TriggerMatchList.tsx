// Copyright (c) 2025 Reliant Labs

/**
 * Recent events, judged against a trigger: one row each, newest first. A row
 * says what the event was (its type in words, what it is about, where), when,
 * and what a delivery of it would do; when it would not start a run, the step
 * that stopped it and why. For a stored trigger a row also says what the
 * trigger actually did when it received the event — the run it started, or
 * the skip — so "why did this not run?" is answered on the row.
 *
 * Status is a dot and words, never a tinted row (web-styling).
 */

import Link from "@/components/forge-ui/link";
import { useIntegrationEventNaming } from "@/hooks/catalog-queries";
import { chatPath } from "@/lib/paths";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import { fateLabel, type MatchFate, type TriggerMatchView } from "@/lib/triggerMatches";
import { cn } from "@/lib/utils";
import { OutcomeBadge } from "./OutcomeBadge";

const FATE_DOT: Record<MatchFate, string> = {
  starts: "bg-info",
  skipped: "bg-warning",
  failed: "bg-danger",
  "not-delivered": "bg-muted-foreground/50",
};

export interface TriggerMatchListProps {
  integration: string;
  events: readonly TriggerMatchView[];
  /** Show what the stored trigger recorded for each event (its events view). */
  showRecorded?: boolean;
  /** Shown when events is empty. */
  empty?: string;
}

export function TriggerMatchList({ integration, events, showRecorded = false, empty = "No events." }: TriggerMatchListProps) {
  const naming = useIntegrationEventNaming();
  if (events.length === 0) {
    return <p className="py-3 text-sm text-muted-foreground">{empty}</p>;
  }
  return (
    <ul className="divide-y divide-border-subtle" data-testid="trigger-match-list">
      {events.map((m) => {
        const where = [m.attributes.project, m.attributes.environment, m.attributes.workload].filter(Boolean).join(" · ");
        return (
          <li key={m.deliveryId} className="flex gap-2.5 px-1 py-2" data-fate={m.fate} data-testid={`trigger-match-${m.deliveryId}`}>
            <span className={cn("mt-1.5 h-2 w-2 shrink-0 rounded-full", FATE_DOT[m.fate])} aria-hidden />
            <div className="min-w-0 flex-1 space-y-0.5">
              <div className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 text-sm">
                <span className="font-medium text-foreground">{naming.event(integration, m.event)}</span>
                {m.subject && <span className="min-w-0 truncate text-foreground">{m.subject}</span>}
                {where && <span className="text-xs text-muted-foreground">{where}</span>}
                {m.occurredAt && (
                  <time dateTime={m.occurredAt} title={formatAbsoluteTime(m.occurredAt)} className="ml-auto shrink-0 text-xs text-muted-foreground">
                    {formatRelativeTime(m.occurredAt)}
                  </time>
                )}
              </div>
              <p className="text-xs text-muted-foreground">
                <span className={cn("font-medium", m.fate === "starts" ? "text-foreground" : "text-muted-foreground")}>{fateLabel(m.fate)}</span>
                {m.fate !== "starts" && m.reason && (
                  <>
                    {" — "}
                    {m.stage && <span>{m.stage}: </span>}
                    <span className="break-words">{m.reason}</span>
                  </>
                )}
              </p>
              {showRecorded && (m.recorded || m.fate !== "not-delivered") && (
                <div className="flex flex-wrap items-center gap-2 pt-0.5 text-xs text-muted-foreground">
                  {m.recorded ? (
                    <>
                      <span>This trigger:</span>
                      <OutcomeBadge outcome={m.recorded.outcome} />
                      {m.recorded.chatId && (
                        <Link href={chatPath(m.recorded.chatId)} className="font-medium text-primary-ink hover:underline">
                          Open the run
                        </Link>
                      )}
                      {/* The detail, unless it is the reason already given above. */}
                      {m.recorded.outcome !== "launched" && m.recorded.outcomeDetail && m.recorded.outcomeDetail !== m.reason && (
                        <span className="break-words">{m.recorded.outcomeDetail}</span>
                      )}
                    </>
                  ) : (
                    <span>No record: it happened before this trigger was listening, or has not been polled yet.</span>
                  )}
                </div>
              )}
            </div>
          </li>
        );
      })}
    </ul>
  );
}
