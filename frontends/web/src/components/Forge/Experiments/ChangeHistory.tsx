// Copyright (c) 2025 Reliant Labs

/**
 * The flag's audit trail (ListChangeEvents), newest first: who did what,
 * whether it was a person, an agent acting for one, or an automation token,
 * and how a gated action was approved. People and agents share this one
 * trail, because they act through the same API.
 */

import { useId } from "react";

import Card from "@/components/forge-ui/card";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useChangeEvents } from "@/hooks/changes-queries";
import type { ChangeEvent } from "@/services/controlPlane/changes/changesTypes";
import { describeChangeError } from "@/services/controlPlane/changes/errors";

import { diffEntryOf } from "./changeModel";

const ACTIONS: Record<string, string> = {
  create: "created it",
  update_draft: "edited the draft",
  set_preview: "changed the preview list",
  launch: "started comparing versions",
  ramp: "changed the percentage",
  roll_out: "changed who gets it",
  stop: "turned it off",
  end_run: "ended the run",
  stop_undeclared: "turned it off",
};

const ACTORS: Record<string, string> = { person: "", agent: " (an agent acting for them)", token: " (automation token)" };

const APPROVALS: Record<string, string> = { console_session: "approved in the console", step_up: "approved with an emailed code", chat_approval: "approved in the Reliant app" };

/**
 * The audit diff's fields, in the page's words; an unknown field shows as
 * sent. The keys are control-plane's (handlers/changes/mutation.go diffFields).
 */
const FIELDS: Record<string, string> = {
  mode: "State",
  percent: "Percentage",
  percent_bp: "Percentage",
  unit: "Percentage of",
  audience: "Who can be included",
  split: "Split",
  metric: "Success metric",
  preview: "Preview list",
  everyone_variant: "Everyone gets",
  rollout_variant: "Rolling out",
  current_run_id: "Run",
  description: "Description",
  autopilot_may_stop: "Autopilot may turn it off",
  reason: "Reason",
  cause: "Why",
};

function describe(event: ChangeEvent, keepsOn: boolean): string {
  // The platform's actor id names the promotion that caused it, not a person.
  const who = event.actorKind === "platform" ? "Reliant, automatically," : `${event.actorId || "Someone"}${ACTORS[event.actorKind] ?? ""}`;
  const stopped = event.action === "stop" || event.action === "stop_undeclared";
  const what = stopped && keepsOn ? "returned it to the default" : (ACTIONS[event.action] ?? event.action);
  const approved = APPROVALS[event.approvalMethod];
  return `${who} ${what}${approved ? `, ${approved}${event.approvedBy && event.approvedBy !== event.actorId ? ` by ${event.approvedBy}` : ""}` : ""}`;
}

export function ChangeHistory({ changeId, keepsOn = false }: { changeId: string; /** The default is on, so stopping never turned it off. */ keepsOn?: boolean }) {
  const id = useId();
  const events = useChangeEvents(changeId);
  return (
    <Card padding="md" aria-labelledby={`${id}-title`} className="space-y-3">
      <h2 id={`${id}-title`} className="text-section text-ink">
        History
      </h2>
      {events.isLoading ? (
        <SkeletonLoader variant="text" count={3} />
      ) : events.error ? (
        <p className="text-ui text-ink-muted">{describeChangeError(events.error)}</p>
      ) : (events.data?.events.length ?? 0) === 0 ? (
        <p className="text-ui text-ink-muted">Nothing has happened to this flag yet.</p>
      ) : (
        <ol className="space-y-3" aria-label="History" data-testid="change-history">
          {events.data!.events.map((event) => (
            <li key={event.id || `${event.revision}-${event.action}`} className="text-ui">
              <div className="flex flex-wrap items-baseline gap-x-2">
                <span className="text-ink">{describe(event, keepsOn)}</span>
                <span className="text-meta text-ink-muted tabular-nums">
                  {`Revision ${event.revision}`}
                  {event.createdAt ? ` · ${event.createdAt.toLocaleString()}` : ""}
                </span>
              </div>
              {event.diff && Object.keys(event.diff).length > 0 && (
                <ul className="mt-0.5 text-ui text-ink-muted">
                  {Object.entries(event.diff).map(([field, entry]) => {
                    const shown = diffEntryOf(field, entry);
                    return (
                      <li key={field}>
                        {FIELDS[field] ?? <span className="font-mono">{field}</span>}:{" "}
                        {"note" in shown ? (
                          <span className="text-ink">{shown.note}</span>
                        ) : (
                          <>
                            <span className="text-ink">{shown.from}</span> → <span className="text-ink">{shown.to}</span>
                          </>
                        )}
                      </li>
                    );
                  })}
                </ul>
              )}
            </li>
          ))}
        </ol>
      )}
    </Card>
  );
}
