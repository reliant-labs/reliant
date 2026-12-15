// Copyright (c) 2026 Reliant Labs

/**
 * The table language every page across several projects speaks (owner
 * mockup "A · Scorecard", 2026-11-30): a flush table, never a card; a sortable
 * header; a pinned "All projects" row of totals the backend made; one row per
 * project or object, the whole row the link into it (a chevron at its end);
 * and one disclosure row folding the projects with nothing to show. No figure
 * cards and no hint banners: what one project's page adds is a line of the
 * page's subtitle.
 *
 * The Overview's scorecard, the per-project breakdowns (ProjectBreakdown) and
 * the merged lists (MergedList) are all drawn from these parts.
 */

import { useState, type MouseEvent, type ReactNode } from "react";
import { useNavigate } from "@tanstack/react-router";
import { ArrowDown, ArrowUp, ChevronRight, Sigma } from "lucide-react";

import { cn } from "@/lib/utils";

import { ProjectMark } from "../../../Layout/ProjectMark";
import { isPlainClick } from "./drillDown";

/** A missing figure: muted, so a row of them reads as quiet, not broken. */
export const DASH = <span className="text-ink-muted">—</span>;

/** The grid every row of one table shares: its columns, and the gutter between them. */
export const TABLE_GRID = "grid gap-x-4 px-3";

/** The first column's track (the project, or the row's object) and the chevron's. */
export const LEAD_TRACK = "minmax(0,1.6fr)";
export const CHEVRON_TRACK = "1.25rem";

/** A table's grid template: the lead column, the data columns, the chevron. */
export function tableTemplate(tracks: readonly (string | undefined)[], lead: string = LEAD_TRACK): string {
  return [lead, ...tracks.map((track) => track ?? "minmax(0,1fr)"), CHEVRON_TRACK].join(" ");
}

// ── The header ──────────────────────────────────────────────────────────────

export type SortDir = "asc" | "desc";

export interface TableSort<K extends string = string> {
  key: K;
  dir: SortDir;
}

export interface HeadColumn<K extends string = string> {
  header: ReactNode;
  align?: "start" | "end";
  /** Set when the column sorts: the key its header toggles. */
  sortKey?: K;
}

/** The header row: the lead column's name, then each column's; a sortable column's head is a button. */
export function TableHead<K extends string>({
  lead = "Project",
  leadSortKey,
  columns,
  template,
  sort,
  onSort,
  testIdPrefix = "aggregate-sort",
}: {
  lead?: ReactNode;
  leadSortKey?: K;
  columns: readonly HeadColumn<K>[];
  template: string;
  sort?: TableSort<K> | null;
  onSort?: (key: K) => void;
  testIdPrefix?: string;
}) {
  const head = (label: ReactNode, key: K | undefined, align: "start" | "end" | undefined, index: number | "lead") =>
    key !== undefined && onSort ? (
      <SortHeader key={index} label={label} sortKey={key} sort={sort ?? null} onSort={onSort} align={align} testId={`${testIdPrefix}-${key}`} />
    ) : (
      <span key={index} role="columnheader" className={cn("min-w-0 truncate", align === "end" && "text-right")}>
        {label}
      </span>
    );
  return (
    <div role="row" className={cn(TABLE_GRID, "h-9 items-center border-b border-border text-meta font-medium text-ink-muted")} style={{ gridTemplateColumns: template }}>
      {head(lead, leadSortKey, undefined, "lead")}
      {columns.map((column, index) => head(column.header, column.sortKey, column.align, index))}
      <span role="columnheader" aria-label="Open" />
    </div>
  );
}

/** A sortable column's head: the active one shows its direction. */
export function SortHeader<K extends string>({
  label,
  sortKey,
  sort,
  onSort,
  align,
  testId,
}: {
  label: ReactNode;
  sortKey: K;
  sort: TableSort<K> | null;
  onSort: (key: K) => void;
  align?: "start" | "end";
  testId?: string;
}) {
  const active = sort?.key === sortKey;
  const Arrow = sort?.dir === "asc" ? ArrowUp : ArrowDown;
  return (
    <span role="columnheader" aria-sort={active ? (sort!.dir === "asc" ? "ascending" : "descending") : "none"} className={cn("min-w-0", align === "end" && "text-right")}>
      <button type="button" onClick={() => onSort(sortKey)} className={cn("inline-flex max-w-full items-center gap-1 rounded-md hover:text-ink", active && "text-ink")} data-testid={testId}>
        <span className="truncate">{label}</span>
        {active && <Arrow className="size-3 shrink-0" aria-hidden="true" />}
      </button>
    </span>
  );
}

/** The next sort after a click on `key`: the other direction on the active column, else `first` on a new one. */
export function nextSort<K extends string>(sort: TableSort<K> | null, key: K, first: SortDir = "desc"): TableSort<K> {
  if (sort?.key === key) return { key, dir: sort.dir === "asc" ? "desc" : "asc" };
  return { key, dir: first };
}

// ── Cells ───────────────────────────────────────────────────────────────────

/** A cell: its figure, and the small line under it. */
export function Cell({
  value,
  sub,
  align,
  className,
  title,
  testId,
}: {
  value: ReactNode;
  sub?: ReactNode;
  align?: "start" | "end";
  className?: string;
  title?: string;
  testId?: string;
}) {
  return (
    <span role="cell" className={cn("min-w-0", align === "end" && "text-right")} title={title} data-testid={testId}>
      <span className={cn("block truncate leading-5", align === "end" && "tabular-nums", className)}>{value}</span>
      {sub !== undefined && sub !== null && sub !== false && <span className="block truncate text-meta leading-[18px] text-ink-muted">{sub}</span>}
    </span>
  );
}

/** The lead cell of a project's row: its mark, its name, and a line under it. */
export function ProjectName({ name, label, sub, title }: { name: string; label?: string; sub?: ReactNode; title?: string }) {
  const shown = label ?? name;
  return (
    <span role="rowheader" className="flex min-w-0 items-start gap-2.5">
      <ProjectMark name={name} className="mt-0.5 size-5 text-meta" />
      <span className="min-w-0">
        <span className="block truncate font-medium leading-5 underline-offset-[3px] group-hover:underline" title={title ?? shown} data-testid="row-project-name">
          {shown}
        </span>
        {sub !== undefined && sub !== null && sub !== false && <span className="block truncate text-meta leading-[18px] text-ink-muted">{sub}</span>}
      </span>
    </span>
  );
}

// ── Rows ────────────────────────────────────────────────────────────────────

const ROW = cn(TABLE_GRID, "items-start border-b border-border-subtle py-2.5");

/** The pinned "All projects" row: the backend's totals over every project in scope, in the table's own columns. */
export function TotalRow({ template, label = "All projects", sub, children, testId = "aggregate-total" }: { template: string; label?: ReactNode; sub?: ReactNode; children: ReactNode; testId?: string }) {
  return (
    <div role="row" className={cn(TABLE_GRID, "items-start border-b border-border bg-surface-sunken py-2.5")} style={{ gridTemplateColumns: template }} data-testid={testId}>
      <span role="rowheader" className="flex min-w-0 items-start gap-2.5">
        <span aria-hidden="true" className="mt-0.5 flex size-5 shrink-0 items-center justify-center rounded-md border border-dashed border-border text-ink-muted">
          <Sigma className="size-3" />
        </span>
        <span className="min-w-0">
          <span className="block truncate font-semibold leading-5">{label}</span>
          {sub !== undefined && sub !== null && <span className="block truncate text-meta leading-[18px] text-ink-muted">{sub}</span>}
        </span>
      </span>
      {children}
      <span />
    </div>
  );
}

/**
 * A row. With `href` the whole row is the link (a plain click calls `onOpen`,
 * any other opens the href as the browser would) and ends in a chevron;
 * without, it opens nothing.
 */
export function TableRow({
  template,
  href,
  onOpen,
  label,
  testId,
  children,
  attrs,
  role = "row",
}: {
  template: string;
  href?: string;
  onOpen?: () => void;
  label?: string;
  testId?: string;
  children: ReactNode;
  /** data-* attributes the row carries. */
  attrs?: Record<`data-${string}`, string>;
  role?: "row" | "listitem";
}) {
  if (!href) {
    return (
      <div role={role} className={ROW} style={{ gridTemplateColumns: template }} data-testid={testId} {...attrs}>
        {children}
        <span />
      </div>
    );
  }
  return (
    <a
      role={role}
      href={href}
      aria-label={label}
      onClick={(event: MouseEvent<HTMLAnchorElement>) => {
        if (!onOpen || !isPlainClick(event)) return;
        event.preventDefault();
        onOpen();
      }}
      data-testid={testId}
      {...attrs}
      style={{ gridTemplateColumns: template }}
      className={cn("no-color group", ROW, "transition-colors hover:bg-ink/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring")}
    >
      {children}
      <ChevronRight className="mt-0.5 size-4 justify-self-end text-ink-muted transition-colors group-hover:text-ink" aria-hidden="true" />
    </a>
  );
}

/** One disclosure row folding the projects with nothing to show; open, it lists them as rows. */
export function IdleFold({ label, names, children, testId = "aggregate-idle" }: { label: string; names: readonly string[]; children: ReactNode; testId?: string }) {
  const [open, setOpen] = useState(false);
  const list = names.join(", ");
  return (
    <div role="rowgroup" data-testid={testId}>
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen((value) => !value)}
        className="flex h-11 w-full min-w-0 items-center gap-2.5 border-b border-border-subtle px-3 text-left text-ui text-ink-muted transition-colors hover:bg-ink/5"
        data-testid={`${testId}-toggle`}
      >
        <ChevronRight className={cn("size-4 shrink-0 transition-transform", open && "rotate-90")} aria-hidden="true" />
        <span className="shrink-0 font-medium text-ink">{label}</span>
        <span className="min-w-0 truncate" title={list}>
          {list}
        </span>
      </button>
      {open && children}
    </div>
  );
}

/** "4 projects" / "1 project". */
export const projectsWord = (n: number) => `${n} ${n === 1 ? "project" : "projects"}`;

// ── Around the table ────────────────────────────────────────────────────────

/** A slim line of totals: each figure in ink, its words muted. For a list, where a pinned row has no columns to fill. */
export function InlineTotals({ items, testId = "aggregate-inline-totals" }: { items: readonly { value: string; label: string; title?: string }[]; testId?: string }) {
  if (items.length === 0) return null;
  return (
    <p className="text-ui text-ink-muted" data-testid={testId}>
      {items.map((item, index) => (
        <span key={item.label} title={item.title}>
          {index > 0 && <span aria-hidden="true"> · </span>}
          <span className="font-medium tabular-nums text-ink">{item.value}</span> {item.label}
        </span>
      ))}
    </p>
  );
}

/** A section's head below a table: its title, a muted word on what it covers, and a link to the whole of it. */
export function SectionHead({ title, meta, link }: { title: ReactNode; meta?: ReactNode; link?: { label: string; href: string; testId: string } }) {
  const navigate = useNavigate();
  return (
    <div className="flex h-8 items-baseline gap-2.5 border-b border-border">
      <h2 className="text-section text-ink">{title}</h2>
      {meta && <span className="min-w-0 truncate text-meta text-ink-muted">{meta}</span>}
      {link && (
        <a
          href={link.href}
          onClick={(event) => {
            if (!isPlainClick(event)) return;
            event.preventDefault();
            void navigate({ href: link.href });
          }}
          className="ml-auto shrink-0 text-ui text-primary-ink hover:underline"
          data-testid={link.testId}
        >
          {link.label}
        </a>
      )}
    </div>
  );
}

/** A choice of a few (a window, a period): one outlined group, the chosen one washed. */
export function SegmentedControl<V extends string>({
  label,
  value,
  options,
  onChange,
  testId,
}: {
  label: string;
  value: V;
  options: readonly { value: V; label: string }[];
  onChange: (next: V) => void;
  testId?: string;
}) {
  return (
    <div role="group" aria-label={label} className="inline-flex h-8 shrink-0 items-center rounded-md border border-border p-0.5" data-testid={testId}>
      {options.map((option) => (
        <button
          key={option.value}
          type="button"
          aria-pressed={value === option.value}
          onClick={() => onChange(option.value)}
          className={cn("h-full rounded-md px-3 text-ui transition-colors", value === option.value ? "bg-ink/5 font-medium text-ink" : "text-ink-muted hover:text-ink")}
          data-testid={testId ? `${testId}-${option.value}` : undefined}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}
