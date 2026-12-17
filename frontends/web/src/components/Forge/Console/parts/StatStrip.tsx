// Copyright (c) 2026 Reliant Labs

/**
 * StatStrip: a dashboard's row of figures, the one way the console lays out
 * KPIs (the Overview's health band, the Tests headline, a page's totals).
 *
 * The row is a grid of equal cells sized by content
 * (`repeat(auto-fit, minmax(12rem, 1fr))`), never a flex row that pushes its
 * last figures to the far edge: a wide screen gets wider cells and, once
 * there is room, more of them per row, not wider gaps between them.
 *
 * Each cell is a label, a figure, an optional delta, optional detail lines
 * and an optional link. The first cell may lead (`lead`): its figure is the
 * page's one `text-figure`, the others `text-2xl`.
 *
 * A delta is grey unless the caller says it crossed a threshold that matters
 * (`significant`): "+1.1ms" on a 180ms p95 is not news, and colouring every
 * change teaches the eye to ignore colour. The threshold is the caller's,
 * because only the caller knows what the figure means.
 */

import type { ReactNode } from "react";
import { ArrowDownRight, ArrowRight, ArrowUpRight, Minus } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { cn } from "@/lib/utils";

/** The status a significant delta signals: bad news, a degradation, or good news. */
export type StatDeltaTone = "danger" | "warning" | "success";

/** A figure's change against a baseline. */
export interface StatDelta {
  /** The change in words, e.g. "+0.11pt vs previous day". */
  text: ReactNode;
  /** Which way it moved: picks the arrow. Null or omitted for no change. */
  direction?: "up" | "down" | null;
  /**
   * The change crossed the caller's threshold. Only then does it take
   * `tone`'s colour; otherwise it is `text-ink-muted`, whatever its sign.
   */
  significant?: boolean;
  /** The colour a significant delta takes. Default `danger`. */
  tone?: StatDeltaTone;
}

/** One cell of a StatStrip. */
export interface StatCell {
  /** Stable key; also the cell's test id suffix (`<strip testId>-<id>`). */
  id: string;
  /** What the figure counts, sentence case: "Error rate". */
  label: ReactNode;
  /** Quiet words beside the label: the window ("Last 24 hours"). */
  hint?: ReactNode;
  /** The figure, formatted. `null` while it loads (a skeleton holds its place). */
  figure: ReactNode | null;
  /**
   * A status dot before the figure, when the figure itself is a state
   * (alerts firing, a failing gate). Status colour is a dot, never the figure.
   */
  status?: "warning" | "danger";
  /** Words for the status dot, for screen readers. */
  statusLabel?: string;
  delta?: StatDelta | null;
  /** Lines under the figure (and its delta): a breakdown, a caveat. */
  detail?: ReactNode;
  /** One level down: rendered as a real link, `text-primary-ink` with an arrow. */
  link?: { label: string; href: string };
}

export interface StatStripProps {
  cells: readonly StatCell[];
  /** The first cell is the page's headline figure (`text-figure`). */
  lead?: boolean;
  /**
   * `card` (default) draws the strip as one card with hairlines between the
   * cells; `bare` sets the cells straight on the page, for a band whose
   * chart sits under it.
   */
  variant?: "card" | "bare";
  /** What the strip is about, for screen readers: "Requests, errors and latency". */
  label?: string;
  testId?: string;
  /** Below the cells, across the whole strip: a chart under the figures. */
  children?: ReactNode;
  className?: string;
}

/** The track sizing: equal cells of at least 12rem, as many per row as fit. */
export const STAT_STRIP_GRID = "grid grid-cols-[repeat(auto-fit,minmax(12rem,1fr))]";

const DELTA_TONE: Record<StatDeltaTone, string> = {
  danger: "text-danger-ink",
  warning: "text-warning-ink",
  success: "text-success-ink",
};

export default function StatStrip({ cells, lead, variant = "card", label, testId, children, className }: StatStripProps) {
  const card = variant === "card";
  const grid = (
    <dl
      className={cn(
        STAT_STRIP_GRID,
        // A card's hairlines are each cell's top and left border; this list
        // sits 1px up and left inside the card's overflow-hidden, so the
        // first row's top and first column's left lines are clipped and only
        // the lines BETWEEN cells show, however the cells wrap.
        card ? "-ml-px -mt-px" : "gap-x-8 gap-y-5"
      )}
    >
      {cells.map((cell, index) => (
        <Cell key={cell.id} cell={cell} lead={!!lead && index === 0} tall={!!lead} card={card} testId={testId ? `${testId}-${cell.id}` : undefined} />
      ))}
    </dl>
  );
  return (
    <section
      aria-label={label}
      data-testid={testId}
      data-variant={variant}
      className={cn("min-w-0", card ? "overflow-hidden rounded-xl border border-border bg-surface" : "space-y-5", className)}
    >
      {grid}
      {children !== undefined && children !== null && <div className={card ? "border-t border-border-subtle p-4" : undefined}>{children}</div>}
    </section>
  );
}

/**
 * `tall`: the strip has a lead, so every figure row takes the lead figure's
 * height and the secondary figures sit on its baseline, their deltas in line.
 */
function Cell({ cell, lead, tall, card, testId }: { cell: StatCell; lead: boolean; tall: boolean; card: boolean; testId?: string }) {
  return (
    <div
      className={cn("flex min-w-0 flex-col gap-1", card && "border-l border-t border-border-subtle p-4")}
      data-testid={testId}
      data-lead={lead || undefined}
    >
      {/* One 20px line for every label, whatever its size, so labels share a baseline across cells. */}
      <dt className="flex h-5 min-w-0 items-baseline gap-2">
        <span className={cn("truncate", lead ? "text-ui font-medium text-ink" : "text-meta font-medium text-ink-muted", "leading-5")}>{cell.label}</span>
        {cell.hint && <span className="truncate text-meta leading-5 text-ink-muted">{cell.hint}</span>}
      </dt>
      <dd className="flex min-w-0 flex-1 flex-col gap-1">
        {/* A strip with a lead sets every figure row at least as tall as the
            lead figure's line, bottom-aligned, so the figures share a baseline. */}
        <div className={cn("flex min-w-0 items-end", tall && "min-h-11")}>
          {cell.figure === null ? (
            <div
              className={cn("animate-pulse rounded-md bg-ink/5 motion-reduce:animate-none", lead ? "h-10 w-40" : "h-8 w-20")}
              aria-busy="true"
              aria-label={typeof cell.label === "string" ? `Loading ${cell.label}` : "Loading"}
              data-testid={testId ? `${testId}-loading` : undefined}
            />
          ) : (
            <div className="flex min-w-0 items-center gap-2">
              {cell.status && <Status tone={cell.status} label={cell.statusLabel} hideLabel={!!cell.statusLabel} />}
              <span className={cn("truncate tabular-nums text-ink", lead ? "text-figure" : "text-2xl font-semibold")} data-testid={testId ? `${testId}-figure` : undefined}>
                {cell.figure}
              </span>
            </div>
          )}
        </div>
        {cell.delta && cell.figure !== null && <DeltaLine delta={cell.delta} testId={testId ? `${testId}-delta` : undefined} />}
        {cell.detail && <div className="space-y-0.5 text-meta text-ink-muted">{cell.detail}</div>}
        {cell.link && (
          <Link
            href={cell.link.href}
            className="mt-auto inline-flex w-fit items-center gap-1 pt-1 text-meta font-medium text-primary-ink underline-offset-2 hover:underline"
          >
            {cell.link.label}
            <ArrowRight className="size-3.5 shrink-0" aria-hidden="true" />
          </Link>
        )}
      </dd>
    </div>
  );
}

function DeltaLine({ delta, testId }: { delta: StatDelta; testId?: string }) {
  const Icon = delta.direction === "up" ? ArrowUpRight : delta.direction === "down" ? ArrowDownRight : Minus;
  return (
    <div
      className={cn("flex min-w-0 items-center gap-1 text-meta tabular-nums", delta.significant ? DELTA_TONE[delta.tone ?? "danger"] : "text-ink-muted")}
      data-testid={testId}
      data-significant={delta.significant || undefined}
    >
      <Icon className="size-3.5 shrink-0" aria-hidden="true" />
      <span className="truncate">{delta.text}</span>
    </div>
  );
}
