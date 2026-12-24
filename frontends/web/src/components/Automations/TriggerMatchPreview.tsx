// Copyright (c) 2025 Reliant Labs

/**
 * "Matches 12 of the last 50 events": a trigger being written (or stored),
 * judged by the server against its source's newest events with the live
 * intake's own code. It answers "would this have fired?" before anything is
 * saved, and names, for each event that would not start a run, the step that
 * stopped it: the event type, an "Only when" attribute, or the filter.
 *
 * The rendering is TriggerMatchList; the query is useTriggerMatches, passed
 * in so the dialog can share one answer between this and the filter field's
 * type-check.
 */

import { useId, useState } from "react";
import { AlertTriangle, RefreshCw } from "lucide-react";

import Button from "@/components/forge-ui/button";
import type { MatchPreviewView } from "@/lib/triggerMatches";
import { matchSummary } from "@/lib/triggerMatches";
import { cn } from "@/lib/utils";
import { TriggerMatchList } from "./TriggerMatchList";

type Shown = "all" | "starts" | "others";

export interface TriggerMatchPreviewProps {
  integration: string;
  /** useTriggerMatches(...) for this trigger. */
  preview: {
    data?: MatchPreviewView;
    isLoading: boolean;
    isFetching: boolean;
    isError: boolean;
    refetch: () => unknown;
  };
  /** Shown before the trigger names an event: nothing to judge yet. */
  idle?: boolean;
  /** Show what the stored trigger recorded for each event (its events view). */
  showRecorded?: boolean;
  title?: string;
}

export function TriggerMatchPreview({ integration, preview, idle = false, showRecorded = false, title = "Preview against recent events" }: TriggerMatchPreviewProps) {
  const ids = useId();
  const [shown, setShown] = useState<Shown>("all");
  const view = preview.data;
  const events = view?.events ?? [];
  const starts = events.filter((m) => m.fate === "starts");
  const others = events.filter((m) => m.fate !== "starts");
  const listed = shown === "starts" ? starts : shown === "others" ? others : events;

  let status: string;
  if (idle) status = "Choose an event to preview";
  else if (preview.isLoading) status = "Reading recent events…";
  else if (preview.isError) status = "The preview could not be loaded";
  else status = view ? matchSummary(view) : "";

  return (
    <section aria-labelledby={`${ids}-title`} className="space-y-2 rounded-xl border border-border p-3" data-testid="trigger-match-preview">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <h4 id={`${ids}-title`} className="text-sm font-semibold text-foreground">
          {title}
        </h4>
        <span role="status" aria-live="polite" aria-busy={preview.isFetching} className="text-sm text-muted-foreground" data-testid="trigger-match-summary">
          {status}
        </span>
        {!idle && (
          <Button
            type="button"
            variant="ghost"
            size="sm"
            className="ml-auto"
            onClick={() => void preview.refetch()}
            loading={preview.isFetching && !preview.isLoading}
            leftIcon={<RefreshCw className="h-3.5 w-3.5" />}
          >
            Refresh
          </Button>
        )}
      </div>

      {view && view.filterProblems.length > 0 && (
        <ul role="alert" aria-label="Filter problems" className="space-y-1">
          {view.filterProblems.map((problem) => (
            <li key={problem} className="flex items-start gap-1.5 text-xs text-warning-ink">
              <AlertTriangle className="mt-0.5 h-3.5 w-3.5 shrink-0" aria-hidden />
              <span>Filter: {problem}</span>
            </li>
          ))}
        </ul>
      )}
      {view?.unavailable && <p className="text-xs text-muted-foreground">{view.unavailable}</p>}
      {view?.note && <p className="text-xs text-muted-foreground">{view.note}</p>}

      {!idle && !preview.isLoading && !preview.isError && !view?.unavailable && events.length > 0 && (
        <>
          <div role="group" aria-label="Show" className="flex flex-wrap gap-1.5">
            {(
              [
                ["all", `All ${events.length}`],
                ["starts", `Would start a run ${starts.length}`],
                ["others", `Would not ${others.length}`],
              ] as const
            ).map(([key, label]) => (
              <button
                key={key}
                type="button"
                aria-pressed={shown === key}
                onClick={() => setShown(key)}
                className={cn(
                  "rounded-full border px-2.5 py-0.5 text-xs focus:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                  shown === key ? "border-foreground/30 bg-foreground/5 text-foreground" : "border-border text-muted-foreground hover:bg-foreground/5",
                )}
              >
                {label}
              </button>
            ))}
          </div>
          <div className="max-h-80 overflow-y-auto">
            <TriggerMatchList
              integration={integration}
              events={listed}
              showRecorded={showRecorded}
              empty={shown === "starts" ? "None of these events would start a run." : "Every one of these events would start a run."}
            />
          </div>
        </>
      )}
    </section>
  );
}
