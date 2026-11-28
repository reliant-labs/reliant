// Copyright (c) 2026 Reliant Labs

/**
 * The merged list an aggregate page shows where its page is a LIST (Tests ›
 * Runs and Flaky tests, Releases, Experiments): one table of the rows of
 * every project in scope, in the order the BACKEND merged them (newest
 * first, by flake rate…), never re-sorted or stitched together from several
 * answers in the browser. Its first column names each row's project
 * (ProjectMark); a row opens its object in that project alone (the run, the
 * test, the release, the change), the way a ProjectBreakdown row opens the
 * project's page. Paging is the backend's too: LoadMore asks for the next
 * page with the cursor the last one gave.
 */

import type { ReactNode } from "react";
import { ChevronRight, Info, Lock } from "lucide-react";
import { Code, ConnectError } from "@connectrpc/connect";

import Button from "@/components/forge-ui/button";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { cn } from "@/lib/utils";

import { navigateWithShellScope } from "../../../Layout/shellScopeNav";
import { ProjectMark } from "../../../Layout/ProjectMark";
import { StateFrame } from "../../Observability/ObsStates";
import { consolePath, type ConsolePage } from "../paths";
import type { SeveralApp } from "../severalProjects";
import { drillDownHref, isPlainClick, useDrillDown } from "./drillDown";

export interface MergedColumn<T> {
  header: ReactNode;
  /** Its grid track; `minmax(0,1fr)` by default. */
  track?: string;
  align?: "start" | "end";
  cell: (row: T) => ReactNode;
}

export interface MergedListProps<T> {
  rows: readonly T[];
  rowKey: (row: T) => string;
  /** The row's forge project: the backend's label on it. "" is a row of no project. */
  projectOf: (row: T) => string;
  /** The page the row opens in its project, or null when it opens nothing. A row of no project opens nothing. */
  pageOf: (row: T) => ConsolePage | null;
  /** The projects in scope: a row's project is named as the shell names it. */
  apps: readonly SeveralApp[];
  /** The columns after Project. */
  columns: readonly MergedColumn<T>[];
  /** The list's accessible name. */
  label: string;
  /** What a row is called to a screen reader, when it opens something. */
  rowLabel?: (row: T) => string;
  rowTestId?: (row: T) => string;
  /** Below the rows: a LoadMore, a note. */
  footer?: ReactNode;
  testId?: string;
}

/** What a row of no project is called: a record made before records carried one. */
export const NO_PROJECT = "(no project)";

const PROJECT_TRACK = "minmax(0,1.4fr)";
const CHEVRON_TRACK = "2rem";
const ROW = "grid items-center gap-4 border-b border-border-subtle px-4 py-2.5 text-ui text-ink last:border-b-0";

/** One table of every project's rows, as the backend merged them. */
export function MergedList<T>({ rows, rowKey, projectOf, pageOf, apps, columns, label, rowLabel, rowTestId, footer, testId = "merged-list" }: MergedListProps<T>) {
  const template = [PROJECT_TRACK, ...columns.map((column) => column.track ?? "minmax(0,1fr)"), CHEVRON_TRACK].join(" ");
  const byApp = new Map(apps.map((app) => [app.app, app]));
  return (
    <div className="overflow-hidden rounded-xl border border-border" data-testid={testId}>
      <div role="list" aria-label={label}>
        <div className="grid items-center gap-4 border-b border-border px-4 py-2 text-meta text-ink-muted" style={{ gridTemplateColumns: template }} aria-hidden="true">
          <span>Project</span>
          {columns.map((column, index) => (
            <span key={index} className={column.align === "end" ? "text-right" : undefined}>
              {column.header}
            </span>
          ))}
          <span />
        </div>
        {rows.map((row) => {
          const project = projectOf(row);
          return (
            <MergedRow
              key={rowKey(row)}
              template={template}
              project={project}
              app={byApp.get(project) ?? null}
              page={project ? pageOf(row) : null}
              label={rowLabel?.(row)}
              testId={rowTestId?.(row)}
            >
              {columns.map((column, index) => (
                <span key={index} className={cn("min-w-0", column.align === "end" && "text-right tabular-nums")}>
                  {column.cell(row)}
                </span>
              ))}
            </MergedRow>
          );
        })}
      </div>
      {footer}
    </div>
  );
}

function MergedRow({
  template,
  project,
  app,
  page,
  label,
  testId,
  children,
}: {
  template: string;
  project: string;
  app: SeveralApp | null;
  page: ConsolePage | null;
  label?: string;
  testId?: string;
  children: ReactNode;
}) {
  const drillDown = useDrillDown();
  const name = app?.name ?? project;
  const mark = (
    <span className="flex min-w-0 items-center gap-2">
      {project ? <ProjectMark name={name} /> : null}
      <span className={cn("min-w-0 truncate", project ? "font-medium" : "text-ink-muted")} data-testid="merged-row-project">
        {project ? name : NO_PROJECT}
      </span>
    </span>
  );
  if (!page) {
    return (
      <div role="listitem" className={ROW} style={{ gridTemplateColumns: template }} data-testid={testId} data-project={project}>
        {mark}
        {children}
        <span />
      </div>
    );
  }
  const href = consolePath(project, page);
  return (
    <a
      role="listitem"
      href={href}
      aria-label={label}
      onClick={(event) => {
        if (!isPlainClick(event)) return;
        event.preventDefault();
        // Into the row's project alone: the shell's one project (its last pick when the shell lists it), on that object's page.
        if (app) drillDown(app, page);
        else navigateWithShellScope(undefined, { to: href });
      }}
      data-testid={testId}
      data-project={project}
      style={{ gridTemplateColumns: template }}
      className={cn("no-color", ROW, "transition-colors hover:bg-ink/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring")}
    >
      {mark}
      {children}
      <ChevronRight className="size-4 justify-self-end text-ink-muted" aria-hidden="true" />
    </a>
  );
}

/** A link into one object of one project alone (a grid's cell): the same page there, with the shell on that project. */
export function DrillDownLink({ project, page, children, className, label, testId }: { project: SeveralApp; page: ConsolePage; children: ReactNode; className?: string; label?: string; testId?: string }) {
  const drillDown = useDrillDown();
  return (
    <a
      href={drillDownHref(project, page)}
      aria-label={label}
      onClick={(event) => {
        if (!isPlainClick(event)) return;
        event.preventDefault();
        drillDown(project, page);
      }}
      className={cn("no-color rounded-md focus:outline-none focus-visible:ring-2 focus-visible:ring-ring", className)}
      data-testid={testId}
    >
      {children}
    </a>
  );
}

/**
 * A merged read that failed, by its Connect code: a refusal says whose access
 * it is about, an older control plane's Unimplemented says the read is not
 * available there (a state, not an error), anything else offers a retry.
 */
export function MergedReadFailed({ error, subject, onRetry, retrying, testId = "merged-read-failed" }: { error: unknown; subject: string; onRetry: () => void; retrying: boolean; testId?: string }) {
  const code = error instanceof ConnectError ? error.code : null;
  if (code === Code.PermissionDenied || code === Code.Unauthenticated) {
    return (
      <StateFrame testId={`${testId}-denied`} icon={<Lock className="h-4 w-4" />} title={`You can't read ${subject}`}>
        <p>Your access does not cover them. Select one project to see what you can read there.</p>
      </StateFrame>
    );
  }
  if (code === Code.Unimplemented) {
    return (
      <StateFrame testId={`${testId}-unavailable`} icon={<Info className="h-4 w-4" />} title={`${subject.charAt(0).toUpperCase()}${subject.slice(1)} aren't available here yet`}>
        <p>This control plane does not serve them. Select one project to see its own page.</p>
      </StateFrame>
    );
  }
  return (
    <StateFrame
      testId={`${testId}-error`}
      tone="error"
      icon={<Info className="h-4 w-4" />}
      title={`Couldn't read ${subject}`}
      actions={
        <Button variant="outline" size="sm" onClick={onRetry} disabled={retrying} data-testid={`${testId}-retry`}>
          {retrying ? "Retrying…" : "Retry"}
        </Button>
      }
    >
      <p>The control plane did not answer.</p>
    </StateFrame>
  );
}

/** A merged read still on its way: the list's shape, so nothing jumps when the rows land. */
export function MergedLoading({ testId = "merged-list-loading" }: { testId?: string }) {
  return (
    <div aria-busy="true" aria-label="Loading" data-testid={testId}>
      <SkeletonLoader variant="table-row" count={4} />
    </div>
  );
}

/** A quiet line about what a list leaves out: a cap, a cut, a selection too large for one read. */
export function ListNote({ children, testId }: { children: ReactNode; testId: string }) {
  return (
    <p className="flex items-center gap-2 text-meta text-ink-muted" data-testid={testId}>
      <Info className="size-3.5 shrink-0" aria-hidden="true" />
      {children}
    </p>
  );
}

/** The next page of a merged list, with the cursor the last one gave; and a retry when it failed. */
export function LoadMore({ hasMore, loading, failed, onLoad, noun, testId = "merged-list-more" }: { hasMore: boolean; loading: boolean; failed: boolean; onLoad: () => void; noun: string; testId?: string }) {
  if (!hasMore && !failed) return null;
  return (
    <div className="flex flex-wrap items-center gap-3 border-t border-border-subtle px-4 py-2">
      <Button variant="ghost" size="sm" onClick={onLoad} loading={loading} data-testid={testId}>
        {failed ? `Retry loading more ${noun}` : `Load more ${noun}`}
      </Button>
      {failed && <span className="text-meta text-danger-ink">The next page didn&apos;t load.</span>}
    </div>
  );
}
