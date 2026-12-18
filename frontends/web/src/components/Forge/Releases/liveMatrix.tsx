// Copyright (c) 2026 Reliant Labs

/**
 * WHAT'S LIVE WHERE: the one matrix the console draws it with. The group's
 * Environments page draws apps × environments with it; one app's Releases
 * page draws its one row of environments (ReleasesList's Pipeline).
 *
 *   columns  one per environment, in the console's order (Console/envOrder.ts),
 *            the scoped one tinted with an ink wash (a selection, not a rule
 *            under every cell);
 *   rows     one per app, led by its tag when there are several;
 *   cells    ONE line (LiveCell): the health dot, the release live there and
 *            how long ago it landed, and how many newer releases wait for it,
 *            with Promote one click away;
 *   footer   a line under the rows: what the apps declare but never deployed.
 *
 * `fill` stretches equal columns over the width (a strip above a list);
 * otherwise the matrix hugs its columns, none wider than 22rem, so a cell's
 * line never floats in a wide empty column.
 */

import type { ReactNode } from "react";

import Link from "@/components/forge-ui/link";
import Status, { type StatusTone } from "@/components/forge-ui/status";
import { cn } from "@/lib/utils";

import { Ago } from "./releaseParts";
import { shortVersion } from "./releaseModel";

/** The selected column: an ink wash on its header and cells. */
const SELECTED = "bg-ink/5";

export interface LiveMatrixColumn {
  key: string;
  label: ReactNode;
  /** The scoped environment's column. */
  selected?: boolean;
}

export interface LiveMatrixRow {
  key: string;
  /** The row's app (an AppTag), when there are several. */
  header?: ReactNode;
  testId?: string;
}

export function LiveMatrix<R extends LiveMatrixRow>({
  columns,
  rows,
  cell,
  cellTestId,
  rowHeaderLabel = "App",
  footer,
  fill = false,
  label,
  testId,
}: {
  columns: readonly LiveMatrixColumn[];
  rows: readonly R[];
  cell: (row: R, column: LiveMatrixColumn) => ReactNode;
  cellTestId?: (row: R, column: LiveMatrixColumn) => string | undefined;
  rowHeaderLabel?: string;
  footer?: ReactNode;
  fill?: boolean;
  label: string;
  testId?: string;
}) {
  const headed = rows.some((row) => row.header !== undefined);
  const span = columns.length + (headed ? 1 : 0);
  return (
    <div
      className={cn("overflow-x-auto rounded-xl border border-border bg-surface", fill ? "w-full" : "w-fit max-w-full")}
      data-testid={testId}
    >
      <table className={cn("border-collapse text-ui text-ink", fill ? "w-full table-fixed" : "w-auto")} aria-label={label}>
        <thead>
          <tr className="border-b border-border">
            {headed && (
              <th scope="col" className="h-9 w-48 px-4 text-left text-meta font-medium text-ink-muted">
                {rowHeaderLabel}
              </th>
            )}
            {columns.map((column) => (
              <th
                key={column.key}
                scope="col"
                aria-current={column.selected ? "true" : undefined}
                className={cn(
                  "h-9 whitespace-nowrap px-4 text-left text-meta font-medium",
                  column.selected ? cn(SELECTED, "text-ink") : "text-ink-muted"
                )}
              >
                {column.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => (
            <tr key={row.key} className="border-b border-border-subtle last:border-b-0" data-testid={row.testId}>
              {headed && (
                <th scope="row" className="h-[var(--table-row-h)] whitespace-nowrap px-4 text-left align-middle font-normal">
                  {row.header}
                </th>
              )}
              {columns.map((column) => (
                <td
                  key={column.key}
                  className={cn("h-[var(--table-row-h)] px-4 align-middle", column.selected && SELECTED)}
                  data-testid={cellTestId?.(row, column)}
                  data-selected={column.selected ? "true" : undefined}
                >
                  {/* Hugging: a column is as wide as its line, at least 15rem and at most 22rem. */}
                  <div className={cn("min-w-0", !fill && "w-max min-w-[15rem] max-w-[22rem]")}>{cell(row, column)}</div>
                </td>
              ))}
            </tr>
          ))}
        </tbody>
        {footer && (
          <tfoot>
            <tr className="border-t border-border">
              <td colSpan={span} className="px-4 py-2.5 text-meta text-ink-muted">
                {footer}
              </td>
            </tr>
          </tfoot>
        )}
      </table>
    </div>
  );
}

/** Newer releases than the live one, and the one click that promotes the newest of them here. */
export interface LiveCellPromote {
  /** What the button says on hover: "Promote v1.8.4 to prod". */
  title: string;
  onClick?: () => void;
  /** Where promoting starts when it cannot open here (the release's page in its app). */
  href?: string;
  /** Promoting is impossible from here: the button is disabled and says why. */
  blockedReason?: string | null;
  testId?: string;
}

/**
 * One environment of one app, on one line: the health dot, the release live
 * there (opening `href`) and its age, then "N newer waiting" and Promote.
 */
export function LiveCell({
  version,
  href,
  at,
  tone = "neutral",
  busy = false,
  statusLabel,
  newer = null,
  promote = null,
  title,
  linkLabel,
  linkTestId,
  empty = "Nothing released",
}: {
  /** The release live there; null or "" before the first deploy. */
  version: string | null;
  href?: string;
  at?: string;
  tone?: StatusTone;
  busy?: boolean;
  /** The dot's words, for screen readers and on hover: "Healthy". */
  statusLabel: string;
  /** How many releases are newer than the live one; null when unknown. */
  newer?: number | null;
  promote?: LiveCellPromote | null;
  /** On hover: who promoted it, how it compares. */
  title?: string;
  linkLabel?: string;
  linkTestId?: string;
  empty?: string;
}) {
  const live = (
    <>
      <Status tone={tone} busy={busy} label={statusLabel} hideLabel size="sm" />
      {version ? (
        <span className="min-w-0 truncate font-medium" title={version}>
          {shortVersion(version)}
        </span>
      ) : (
        <span className="text-ink-muted">{empty}</span>
      )}
      {version && at && <Ago at={at} className="shrink-0 text-meta text-ink-muted" />}
    </>
  );
  return (
    <div className="flex min-w-0 items-center gap-3 whitespace-nowrap" title={title}>
      {href ? (
        <Link
          href={href}
          aria-label={linkLabel}
          className="no-color flex min-w-0 items-center gap-2 rounded-md text-ink hover:underline"
          data-testid={linkTestId}
        >
          {live}
        </Link>
      ) : (
        <span className="flex min-w-0 items-center gap-2" data-testid={linkTestId}>
          {live}
        </span>
      )}
      {newer !== null && newer > 0 && (
        <span className="flex shrink-0 items-center gap-2">
          <span className="text-meta text-ink-muted">{newer} newer waiting</span>
          {promote && <PromoteButton promote={promote} />}
        </span>
      )}
    </div>
  );
}

const PROMOTE =
  "no-color inline-flex h-6 items-center rounded-md border border-border-strong bg-surface px-2 text-meta font-medium text-ink transition-colors hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:opacity-50";

function PromoteButton({ promote }: { promote: LiveCellPromote }) {
  if (promote.href && !promote.onClick) {
    return (
      <Link href={promote.href} className={PROMOTE} title={promote.title} data-testid={promote.testId}>
        Promote
      </Link>
    );
  }
  const blocked = promote.blockedReason ?? null;
  return (
    <button
      type="button"
      className={PROMOTE}
      disabled={!!blocked}
      title={blocked ?? `${promote.title}…`}
      onClick={promote.onClick}
      data-testid={promote.testId}
    >
      Promote
    </button>
  );
}

/** How many releases in `versions` (newest first) are newer than `live`; null when `live` is not among them. */
export function newerThan(versions: readonly string[] | null | undefined, live: string | null | undefined): number | null {
  if (!versions || !live) return null;
  const index = versions.indexOf(live);
  return index < 0 ? null : index;
}
