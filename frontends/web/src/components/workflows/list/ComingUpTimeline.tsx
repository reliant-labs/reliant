// Copyright (c) 2025 Reliant Labs

/**
 * "Coming up": the next 24 hours as a horizontal strip, one lane per
 * schedule trigger that is on, a tick at each fire (research/WORKFLOW_UI.md §7.2). It
 * answers "what happens overnight", which a list sorted by next fire cannot.
 *
 * What is drawn is decided in comingUp.ts. Ticks are decoration for sighted
 * users; the same fires are listed in a visually hidden ordered list.
 */

import { useEffect, useId, useState } from "react";

import type { Trigger } from "@/hooks/trigger-model";
import { useOwnerTimeZone } from "@/hooks/useOwnerTimeZone";
import { formatZonedClock } from "@/lib/cronSchedule";
import { isOwnerTimeZone, ownerTimeZoneLabel, resolveTimeZone } from "@/lib/timeZone";
import { automationHref } from "@/lib/workflowsArea";
import { MAX_TIMELINE_LANES, TIMELINE_WINDOW_MS, timelineModel, type TimelineLane } from "./comingUp";

/** Re-render on the minute so the strip slides with time. */
function useMinuteClock(): number {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    const id = window.setInterval(() => setNow(Date.now()), 60_000);
    return () => window.clearInterval(id);
  }, []);
  return now;
}

/** "Nightly triage · 09:00 Europe/London". */
export function tickLabel(name: string, tick: number, timezone: string, ownerZone?: string): string {
  const named = isOwnerTimeZone(timezone) ? ownerTimeZoneLabel(ownerZone) : timezone;
  return `${name} · ${formatZonedClock(tick, resolveTimeZone(timezone, ownerZone))} ${named}`;
}

/** Hour marks in the viewer's own clock, every 6 hours across the window. */
function hourMarks(start: number, end: number): Array<{ at: number; label: string }> {
  const SIX_HOURS = 6 * 60 * 60 * 1000;
  const first = new Date(start);
  first.setMinutes(0, 0, 0);
  first.setHours(first.getHours() + 1);
  while (first.getHours() % 6 !== 0) first.setHours(first.getHours() + 1);
  const marks: Array<{ at: number; label: string }> = [];
  for (let at = first.getTime(); at < end; at += SIX_HOURS) {
    marks.push({
      at,
      label: new Date(at).toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" }),
    });
  }
  return marks;
}

const SR_TICKS_PER_LANE = 3;

export function ComingUpTimeline({ triggers, now: nowOverride }: { triggers: Trigger[]; now?: number }) {
  const clock = useMinuteClock();
  const now = nowOverride ?? clock;
  const headingId = useId();
  const ownerZone = useOwnerTimeZone();
  const model = timelineModel(triggers, now, TIMELINE_WINDOW_MS, MAX_TIMELINE_LANES, ownerZone);

  if (model.lanes.length === 0) return null;

  const span = model.end - model.start;
  const position = (at: number) => `${((at - model.start) / span) * 100}%`;
  const marks = hourMarks(model.start, model.end);

  return (
    <section aria-labelledby={headingId} data-testid="coming-up-timeline">
      <div>
        <div className="flex items-baseline gap-2">
          <h2 id={headingId} className="text-ui font-medium text-foreground">
            Coming up
          </h2>
          <span className="text-meta text-muted-foreground">Next 24 hours</span>
        </div>

        <div className="pt-3" aria-hidden="true">
          <div className="grid grid-cols-[minmax(0,10rem)_minmax(0,1fr)] gap-x-4 gap-y-1.5">
            <div />
            <div className="relative h-4 text-meta tabular-nums text-muted-foreground">
              <span className="absolute left-0">Now</span>
              {marks.map((mark) => (
                <span key={mark.at} className="absolute -translate-x-1/2" style={{ left: position(mark.at) }}>
                  {mark.label}
                </span>
              ))}
            </div>

            {model.lanes.map((lane) => (
              <Lane key={lane.trigger.id} lane={lane} position={position} marks={marks.map((m) => m.at)} ownerZone={ownerZone} />
            ))}
          </div>
          {model.hiddenCount > 0 && (
            <p className="mt-3 text-meta text-muted-foreground" data-testid="coming-up-more">
              +{model.hiddenCount} more
            </p>
          )}
        </div>

        <ol className="sr-only" aria-label="Upcoming runs in the next 24 hours">
          {model.lanes.map((lane) => (
            <li key={lane.trigger.id}>
              {lane.ticks.length === 0
                ? `${lane.trigger.name}: nothing in the next 24 hours`
                : [
                    ...lane.ticks.slice(0, SR_TICKS_PER_LANE).map((tick) => tickLabel(lane.trigger.name, tick, lane.timezone, ownerZone)),
                    ...(lane.ticks.length > SR_TICKS_PER_LANE
                      ? [`and ${lane.ticks.length - SR_TICKS_PER_LANE} more`]
                      : []),
                  ].join("; ")}
            </li>
          ))}
          {model.hiddenCount > 0 && <li>{model.hiddenCount} more automations not shown</li>}
        </ol>
      </div>
    </section>
  );
}

function Lane({
  lane,
  position,
  marks,
  ownerZone,
}: {
  lane: TimelineLane;
  position: (at: number) => string;
  marks: number[];
  ownerZone?: string;
}) {
  return (
    <>
      <a href={automationHref(lane.trigger)} tabIndex={-1} className="no-color truncate text-meta text-foreground hover:underline">
        {lane.trigger.name}
      </a>
      <div
        className="relative h-5 rounded-md border-b border-border bg-background"
        data-testid={`coming-up-lane-${lane.trigger.id}`}
      >
        {marks.map((at) => (
          <span key={at} className="absolute inset-y-1 w-px bg-border-subtle" style={{ left: position(at) }} />
        ))}
        {lane.ticks.map((tick) => (
          <span
            key={tick}
            title={tickLabel(lane.trigger.name, tick, lane.timezone, ownerZone)}
            data-testid="coming-up-tick"
            className="absolute inset-y-0.5 w-1 -translate-x-1/2 rounded-full bg-primary"
            style={{ left: position(tick) }}
          />
        ))}
      </div>
    </>
  );
}
