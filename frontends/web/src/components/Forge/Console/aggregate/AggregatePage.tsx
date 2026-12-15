// Copyright (c) 2026 Reliant Labs

/**
 * The frame every aggregate page shares (registry.ts), in the Overview
 * scorecard's language (AggregateTable.tsx), top to bottom:
 *
 *   Title                                  [a window or period control]
 *   N projects, <coverage>. <what one project's page adds>.
 *   [a slim line of totals]                for a list, which has no columns to total
 *   Project | … | ›                        a flush table:
 *     All projects                           the pinned row of the backend's totals
 *     one row per project                    the whole row opens that project's page
 *     › 3 projects with no data yet          one disclosure row folding the rest
 *
 * No figure cards and no hint banner (owner, 2026-11-30). Totals are never
 * summed or averaged in the browser beyond adding counts the backend gave per
 * project: a page passes the backend's aggregate, or none; a percentile is
 * never combined across projects. A row the reader may not see, or with
 * nothing recorded, says so (ProjectRowState).
 */

import { useMemo, useState, type ComponentType, type ReactNode } from "react";

import { cn } from "@/lib/utils";

import type { ConsolePage } from "../paths";
import type { SeveralApp } from "../severalProjects";
import { Cell, IdleFold, nextSort, ProjectName, projectsWord, TableHead, tableTemplate, TableRow, TotalRow, type TableSort } from "./AggregateTable";
import { drillDownHref, useDrillDown } from "./drillDown";
import { displayNames } from "./projectNames";

/** "N projects" or "Every project": the scope an aggregate covers. */
export function scopeLabel(mode: "many" | "all", count: number): string {
  if (mode === "all") return "Every project";
  return count === 1 ? "1 project" : `${count} projects`;
}

/** One figure the backend computed over every project in scope, formatted. */
export interface AggregateTotal {
  label: string;
  /** Already formatted ("1,204", "92.4%"). */
  value: string;
  /** What the figure counts, for its tooltip. */
  title?: string;
}

export interface AggregatePageFrameProps {
  title: string;
  mode: "many" | "all";
  /** How many projects are in scope. */
  count: number;
  /** What the figures cover, after the scope: "in prod over the last 24 hours". */
  coverage?: string;
  /** What one project's page shows that this one does not, as a sentence of the subtitle: "Open one to pick a branch." */
  more?: string;
  /** A slim line of totals under the subtitle (InlineTotals), for a page with no pinned row. */
  summary?: ReactNode;
  /** Beside the title: a window or period control. */
  actions?: ReactNode;
  /** The table, and anything under it. */
  children: ReactNode;
  testId?: string;
}

/** An aggregate page: title and scope, then the table. */
export function AggregatePage({ title, mode, count, coverage, more, summary, actions, children, testId = "aggregate-page" }: AggregatePageFrameProps) {
  const scope = scopeLabel(mode, count);
  return (
    <div className="mx-auto min-w-0 max-w-[var(--page-max)]" data-testid={testId}>
      <div className="mb-5 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-title text-ink">{title}</h1>
          <p className="mt-1 text-ui text-ink-muted" data-testid="aggregate-scope">
            {coverage ? `${scope}, ${coverage}.` : `${scope}.`}
            {more && <span data-testid="aggregate-more"> {more}</span>}
          </p>
          {summary && <div className="mt-1">{summary}</div>}
        </div>
        {actions}
      </div>
      <div className="min-w-0 space-y-4">{children}</div>
    </div>
  );
}

/**
 * Whether a project's row has data to show: `ok`; `no-access`, the reader
 * may not see this project's data (the row opens nothing); `no-data`, it has
 * nothing recorded yet; `not-included`, this read did not cover the project.
 * Both still open the project's own page.
 */
export type ProjectAccess = "ok" | "no-access" | "no-data" | "not-included";

const ACCESS_WORDS: Record<Exclude<ProjectAccess, "ok">, string> = {
  "no-access": "No access",
  "no-data": "No data yet",
  "not-included": "Not included in this read",
};

/** A row's access state, across its data columns. */
export function ProjectRowState({ state }: { state: Exclude<ProjectAccess, "ok"> }) {
  return (
    // Runtime geometry: every data column, between the Project column and the chevron.
    <span role="cell" className="min-w-0 truncate leading-5 text-ink-muted" style={{ gridColumn: "2 / -2" }} data-testid={`project-row-state-${state}`}>
      {ACCESS_WORDS[state]}
    </span>
  );
}

export interface BreakdownColumn {
  /** The column's head. */
  header: ReactNode;
  /** Its grid track; `minmax(0,1fr)` by default. */
  track?: string;
  /** Where the head sits; a row's cell aligns itself the same way. */
  align?: "start" | "end";
  /** Set when the column sorts: a project's value in it, null when it has none (it sorts last either way). */
  sortValue?: (project: SeveralApp) => number | string | null;
}

export interface ProjectBreakdownProps {
  /** The projects, one row each, in the order they show until a column is sorted. */
  projects: readonly SeveralApp[];
  /** The page a row opens, for its project alone. */
  page: ConsolePage;
  /** The data columns after Project. */
  columns: readonly BreakdownColumn[];
  /** A row's data cells, one element per column: a component, so a row may read its own project's hooks. */
  Cells: ComponentType<{ project: SeveralApp }>;
  /** A row's access; `ok` (cells) by default. */
  accessOf?: (project: SeveralApp) => ProjectAccess;
  /** The test id of a project's row; `aggregate-row-<key>` by default. */
  rowTestId?: (project: SeveralApp) => string;
  /** The pinned "All projects" row's cells, one per column: the backend's totals. None, no row. */
  total?: ReactNode;
  /** The line under "All projects". */
  totalSub?: ReactNode;
  /** The line under a project's name; its app's name when that differs. */
  subOf?: (project: SeveralApp) => ReactNode;
  /** Which rows fold into the one disclosure row: by default, those with no data (one the read left out stays a row, never read as empty). */
  folds?: (access: ProjectAccess) => boolean;
  /** The disclosure row's words for `n` folded projects. */
  foldLabel?: (n: number) => string;
  /** The table's accessible name. */
  label?: string;
  testId?: string;
}

const foldsByDefault = (access: ProjectAccess) => access === "no-data";

/** The per-project breakdown: Project, the page's columns, a pinned total, a way into each project alone, the idle folded. */
export function ProjectBreakdown({
  projects,
  page,
  columns,
  Cells,
  accessOf,
  rowTestId,
  total,
  totalSub,
  subOf,
  folds = foldsByDefault,
  foldLabel = (n) => `${projectsWord(n)} with no data yet`,
  label = "Projects",
  testId = "project-breakdown",
}: ProjectBreakdownProps) {
  const template = tableTemplate(columns.map((column) => column.track));
  const names = useMemo(() => displayNames(projects), [projects]);
  const [sort, setSort] = useState<TableSort<string> | null>(null);
  const access = (project: SeveralApp) => accessOf?.(project) ?? "ok";
  const shown = projects.filter((project) => !folds(access(project)));
  const folded = projects.filter((project) => folds(access(project)));
  const sorted = useMemo(() => {
    const column = sort ? columns[Number(sort.key)] : undefined;
    if (!sort || !column?.sortValue) return shown;
    const value = column.sortValue;
    return [...shown].sort((a, b) => compareValues(value(a), value(b), sort.dir));
  }, [shown, sort, columns]);
  const row = (project: SeveralApp) => (
    <BreakdownRow
      key={project.key}
      project={project}
      label={names.get(project.key) ?? project.name}
      sub={subOf ? subOf(project) : project.app !== project.name ? project.app : undefined}
      page={page}
      template={template}
      access={access(project)}
      Cells={Cells}
      testId={rowTestId ? rowTestId(project) : `aggregate-row-${project.key}`}
    />
  );
  return (
    <div role="table" aria-label={label} className="min-w-0 text-ui text-ink" data-testid={testId}>
      <TableHead
        columns={columns.map((column, index) => ({ header: column.header, align: column.align, sortKey: column.sortValue ? String(index) : undefined }))}
        template={template}
        sort={sort}
        onSort={(key) => setSort((current) => nextSort(current, key))}
      />
      {total && (
        <TotalRow template={template} sub={totalSub}>
          {total}
        </TotalRow>
      )}
      {sorted.map(row)}
      {folded.length > 0 && (
        <IdleFold label={foldLabel(folded.length)} names={folded.map((project) => names.get(project.key) ?? project.name)}>
          {folded.map(row)}
        </IdleFold>
      )}
    </div>
  );
}

/** Two values in `dir`, a missing one last either way. */
function compareValues(a: number | string | null, b: number | string | null, dir: "asc" | "desc"): number {
  if (a === null || b === null) return a === null ? (b === null ? 0 : 1) : -1;
  const order = typeof a === "number" && typeof b === "number" ? a - b : String(a).localeCompare(String(b));
  return dir === "asc" ? order : -order;
}

function BreakdownRow({
  project,
  label,
  sub,
  page,
  template,
  access,
  Cells,
  testId,
}: {
  project: SeveralApp;
  label: string;
  sub: ReactNode;
  page: ConsolePage;
  template: string;
  access: ProjectAccess;
  Cells: ComponentType<{ project: SeveralApp }>;
  testId: string;
}) {
  const drillDown = useDrillDown();
  const cells = access === "ok" ? <Cells project={project} /> : <ProjectRowState state={access} />;
  return (
    <TableRow
      template={template}
      // A project the reader may not see opens nothing: its page would only say so again.
      href={access === "no-access" ? undefined : drillDownHref(project, page)}
      // Into this project alone: the shell's one project, on the same page of its app.
      onOpen={() => drillDown(project, page)}
      label={`Open ${label}`}
      testId={testId}
      attrs={{ "data-access": access }}
    >
      <ProjectName name={project.name} label={label} sub={sub} />
      {cells}
    </TableRow>
  );
}

/** A figure of the pinned row that the browser does not make across projects: a percentile, a rate of rates. */
export function NotCombined({ align = "end", why }: { align?: "start" | "end"; why: string }) {
  return <Cell align={align} value={<span className="text-ink-muted">—</span>} sub="not combined" title={why} className={cn(align === "end" && "text-right")} />;
}
