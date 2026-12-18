// Copyright (c) 2026 Reliant Labs

/**
 * Tests › Runs' timeline: when the list is filtered to a commit, its runs on
 * a shared time axis, one row per run, so a gate's wall time reads lane by
 * lane (which ran side by side, which waited for which). The model is
 * timelineModel.ts; this only draws it.
 *
 * A bar is the run's start to its finish (to now while it runs), filled by
 * its outcome; a lane that records no tests (lint, build, a wait) is hatched
 * and says so. Each row opens its run.
 */

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import type { TestRun } from "@/services/controlPlane/tests/types";
import { cn } from "@/lib/utils";

import { formatCores, formatDuration, formatWhen } from "../Observability/format";
import { commitTimeline, eventWords, formatOffset, formatWall, SESSION_GAP_MS, type TimelineGroup, type TimelineRow, type TimelineState } from "./timelineModel";
import { shortSha } from "./testsModel";
import { Section } from "./TestsParts";

/** The hatch over a no-tests lane's fill: data geometry, so an inline style (Ml/kit/charts.tsx draws its gaps the same way). */
const HATCH = "repeating-linear-gradient(135deg, transparent 0 3px, hsl(var(--card) / 0.6) 3px 5px)";

const FILL: Record<TimelineState, string> = {
  passed: "bg-success/70",
  failed: "bg-danger",
  running: "bg-info animate-pulse motion-reduce:animate-none",
  undetermined: "bg-ink-muted/40",
};

const STATE_WORDS: Record<TimelineState, string> = {
  passed: "passed",
  failed: "failed",
  running: "running",
  undetermined: "undetermined",
};

/** The label column, the track, then wall time and CPU: one grid for the axis and every row. */
const GRID = "grid grid-cols-[minmax(7rem,12rem)_minmax(0,1fr)_4.5rem_5.5rem] items-center gap-x-3";

export interface CommitTimelineCardProps {
  runs: readonly TestRun[];
  runHref: (run: TestRun) => string;
  now: number;
  /** The list has more pages: the timeline draws only what is loaded. */
  partial?: boolean;
  /** Additional Runs filters can exclude lanes from each gate. */
  filtered?: boolean;
}

export function CommitTimelineCard({ runs, runHref, now, partial, filtered }: CommitTimelineCardProps) {
  const timeline = commitTimeline(runs, now);
  if (timeline.groups.length === 0 && timeline.undated.length === 0) return null;
  const several = timeline.groups.length > 1;
  return (
    <Section
      title="Timeline"
      note={
        several
          ? `${timeline.groups.length} gates of this commit, newest first: runs are grouped by event and host, and a gap of ${SESSION_GAP_MS / 60_000} minutes starts a new one.`
          : "When each lane ran: side by side, or one after another."
      }
      testId="tests-timeline"
      flush
    >
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 px-4 pb-2 text-meta text-ink-muted" aria-hidden="true">
        <Status tone="success" size="sm" label="Passed" />
        <Status tone="danger" size="sm" label="Failed" />
        <span className="inline-flex items-center gap-2">
          <span className="inline-block h-2.5 w-4 rounded-md bg-ink-muted/40" style={{ backgroundImage: HATCH }} />
          No tests (lint, build, a wait)
        </span>
      </div>
      {timeline.groups.map((group) => (
        <GateTimeline key={group.key} group={group} runHref={runHref} now={now} incomplete={!!(filtered || partial || timeline.undated.length)} />
      ))}
      {(filtered || partial || timeline.undated.length > 0) && (
        <div className="space-y-1 border-t border-border-subtle px-4 py-2 text-meta text-ink-muted">
          {filtered && <p data-testid="tests-timeline-filtered">Filtered subset: only matching runs are drawn, not the complete gate. Clear lane, status, source, branch and environment filters to see every lane.</p>}
          {partial && <p data-testid="tests-timeline-partial">Only the runs loaded below are drawn: load more runs to complete the timeline.</p>}
          {timeline.undated.length > 0 && (
            <p data-testid="tests-timeline-undated">
              {timeline.undated.length === 1 ? "1 run has" : `${timeline.undated.length} runs have`} no start time and {timeline.undated.length === 1 ? "is" : "are"} not drawn.
            </p>
          )}
        </div>
      )}
    </Section>
  );
}

function GateTimeline({ group, runHref, now, incomplete }: { group: TimelineGroup; runHref: (run: TestRun) => string; now: number; incomplete: boolean }) {
  const parallel = group.spanMs > 0 ? group.sumWallMs / group.spanMs : null;
  const name = `${eventWords(group.event)} of ${shortSha(group.gitCommit)}`;
  return (
    <div className="border-t border-border-subtle px-4 py-3" data-testid="tests-timeline-gate" data-event={group.event} data-host={group.host}>
      <div className="mb-3 flex flex-wrap items-baseline gap-x-3 gap-y-1">
        <p className="text-ui font-medium text-ink">
          {eventWords(group.event)} of{" "}
          <code className="font-mono text-code" title={group.gitCommit}>
            {shortSha(group.gitCommit)}
          </code>
          {group.host && <span className="font-normal text-ink-muted"> on {group.host}</span>}
        </p>
        <p className="text-meta text-ink-muted">started {formatWhen(group.startMs, now)}</p>
      </div>
      {!incomplete && <dl className="mb-3 flex flex-wrap gap-x-6 gap-y-1 text-ui" data-testid="tests-timeline-summary">
        <div className="flex gap-1.5">
          <dt className="text-ink-muted">Span</dt>
          <dd className="font-medium tabular-nums text-ink" data-testid="tests-timeline-span">
            {formatWall(group.spanMs)}
            {group.running && <span className="font-normal text-ink-muted"> so far</span>}
          </dd>
        </div>
        <div className="flex gap-1.5" title="Every lane's wall time added up: the span if nothing had run in parallel">
          <dt className="text-ink-muted">Lanes added up</dt>
          <dd className="tabular-nums text-ink" data-testid="tests-timeline-sum">
            {formatWall(group.sumWallMs)}
            {parallel !== null && parallel >= 1.05 && <span className="text-ink-muted"> ({parallel.toFixed(1)}× in parallel)</span>}
          </dd>
        </div>
        <div className="flex gap-1.5" title="The lane that finished last: what the gate waited for at the end">
          <dt className="text-ink-muted">Critical path ends with</dt>
          <dd className="font-mono text-code text-ink" data-testid="tests-timeline-critical">
            {group.lastRow.label}
          </dd>
        </div>
      </dl>}
      <div className={cn(GRID, "pb-1 text-meta text-ink-muted")} aria-hidden="true">
        <span>Lane</span>
        <span className="relative h-4">
          {group.ticks.map((tick) => (
            <span key={tick.label} className={cn("absolute top-0 whitespace-nowrap tabular-nums", tick.offset > 0 && "-translate-x-1/2")} style={{ left: `${tick.offset * 100}%` }}>
              {tick.label}
            </span>
          ))}
        </span>
        <span className="text-right">Wall</span>
        <span className="text-right">CPU</span>
      </div>
      <ul aria-label={`Lanes of the ${name}`}>
        {group.rows.map((row) => (
          <li key={row.run.runId}>
            <TimelineBar row={row} group={group} href={runHref(row.run)} />
          </li>
        ))}
      </ul>
    </div>
  );
}

function TimelineBar({ row, group, href }: { row: TimelineRow; group: TimelineGroup; href: string }) {
  const words = `${row.label}${row.run.noTests ? " (no tests)" : ""}: ${STATE_WORDS[row.state]}, ${formatWall(row.wallMs)}${row.state === "running" ? " so far" : ""}, from ${formatOffset(row.startMs - group.startMs)}`;
  return (
    <Link
      href={href}
      aria-label={words}
      title={words}
      className={cn(GRID, "h-[var(--row-h)] rounded-md hover:bg-ink/5 focus-visible:ring-2 focus-visible:ring-ring")}
      data-testid={`tests-timeline-row-${row.run.runId}`}
      data-state={row.state}
    >
      <span className="flex min-w-0 items-center gap-1.5">
        <span className="truncate font-mono text-code text-ink">{row.label}</span>
        {row.run.noTests && <Tag className="shrink-0">no tests</Tag>}
      </span>
      <span className="relative h-full">
        {group.ticks.map((tick) => (
          <span key={tick.label} className="absolute inset-y-0 border-l border-border-subtle" style={{ left: `${tick.offset * 100}%` }} aria-hidden="true" />
        ))}
        <span
          className={cn("absolute inset-y-1.5 rounded-md", FILL[row.state])}
          style={{
            left: `${row.offset * 100}%`,
            width: `max(${row.width * 100}%, 2px)`,
            backgroundImage: row.run.noTests ? HATCH : undefined,
          }}
          data-testid="tests-timeline-bar"
        />
      </span>
      <span className="text-right tabular-nums text-ink">{formatWall(row.wallMs)}</span>
      <span className="text-right tabular-nums text-ink-muted" title={row.cpuMs === null ? "No CPU time recorded for this run" : `${formatDuration(row.cpuMs)} of CPU`}>
        {row.cores === null ? "—" : formatCores(row.cores)}
      </span>
    </Link>
  );
}
