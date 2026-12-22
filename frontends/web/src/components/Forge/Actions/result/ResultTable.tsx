// Copyright (c) 2026 Reliant Labs

/**
 * A repeated message as a table: sorted in the browser over the rows loaded,
 * its columns chosen in the data browser's column picker, and downloadable
 * as CSV.
 *
 * It starts with the columns that fit. Fields are in reading order, so the
 * ones that do not fit are dropped from the end; from five rows a column with
 * one value on every row is named above the table instead (DataTable's rule).
 * Both are still in the picker, and in the CSV.
 */

import { useEffect, useLayoutEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { Download } from "lucide-react";

import Button from "@/components/forge-ui/button";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { cn } from "@/lib/utils";

import ConsoleSection from "../../Console/parts/ConsoleSection";
import { ColumnPicker } from "../../Data/ColumnPicker";
import { downloadCsv, resultCsv } from "./resultCsv";
import { compareShown, show, valueOf, type ResultField } from "./responseShape";
import { ResultValue } from "./ResultValue";

type TableRow = { row: unknown; index: number } & Record<string, unknown>;

/** Fewer rows than this say nothing by agreeing. */
const CONSTANT_MIN_ROWS = 5;
/** Never drop below this many columns: past it the table scrolls sideways. */
const MIN_COLUMNS = 3;

const NUMERIC = new Set(["number", "money", "list"]);

/** The columns whose cells all read the same, with what they read. */
function constantColumns(columns: readonly ResultField[], rows: readonly unknown[]): { column: ResultField; text: string }[] {
  if (rows.length < CONSTANT_MIN_ROWS) return [];
  return columns.flatMap((column) => {
    if (column.redacted) return [];
    const first = show(column, valueOf(rows[0], column), { row: rows[0] });
    const same = rows.every((row) => show(column, valueOf(row, column), { row }).text === first.text);
    return same ? [{ column, text: first.empty ? "" : first.text }] : [];
  });
}

export function ResultTable({
  title,
  label,
  columns: all,
  rows,
  csvName,
  footer,
  nested,
  open,
  testId,
}: {
  title: ReactNode;
  /** The table's accessible name. */
  label: string;
  columns: readonly ResultField[];
  rows: readonly unknown[];
  csvName: string;
  footer?: ReactNode;
  /** Inside a section's card: a heading and a bordered table, never a card in a card. */
  nested?: boolean;
  /** Rows open (in the side panel): which one is, by its place in `rows`, and what one is called. */
  open?: { index: number | null; label: (row: unknown) => string; onOpen: (index: number) => void };
  testId?: string;
}) {
  const [sort, setSort] = useState<{ key: string; direction: "asc" | "desc" } | null>(null);
  const [chosen, setChosen] = useState<string[] | null>(null);
  const [dropped, setDropped] = useState(0);
  const [measured, setMeasured] = useState(0);
  const frame = useRef<HTMLDivElement>(null);

  const constant = useMemo(() => constantColumns(all, rows), [all, rows]);
  const varying = useMemo(() => {
    const left = all.filter((column) => !constant.some((c) => c.column.key === column.key));
    return left.length > 0 ? left : [...all];
  }, [all, constant]);
  const columns = chosen ? all.filter((column) => chosen.includes(column.key)) : varying.slice(0, Math.max(MIN_COLUMNS, varying.length - dropped));
  const said = constant.filter((c) => !columns.includes(c.column));

  // Before paint: drop one column from the end until the table fits its frame.
  useLayoutEffect(() => {
    const scroller = frame.current?.querySelector("table")?.parentElement;
    if (!scroller || chosen || varying.length - dropped <= MIN_COLUMNS) return;
    if (scroller.scrollWidth > scroller.clientWidth + 1) setDropped((n) => n + 1);
  }, [chosen, varying, rows, dropped, measured]);
  // A wider frame may fit more columns, and fonts arriving late change what fits.
  useEffect(() => {
    const element = frame.current;
    if (!element || typeof ResizeObserver === "undefined") return;
    let width = element.clientWidth;
    const observer = new ResizeObserver(() => {
      if (element.clientWidth === width) return;
      width = element.clientWidth;
      setDropped(0);
      setMeasured((n) => n + 1);
    });
    observer.observe(element);
    let live = true;
    void document.fonts?.ready.then(() => live && setMeasured((n) => n + 1));
    return () => {
      live = false;
      observer.disconnect();
    };
  }, []);

  const sorted = useMemo(() => {
    const data: TableRow[] = rows.map((row, index) => ({ row, index }));
    const column = sort && all.find((c) => c.key === sort.key);
    if (!column) return data;
    const cells = new Map(data.map((d) => [d.index, show(column, valueOf(d.row, column), { row: d.row })]));
    return data.sort((a, b) => compareShown(cells.get(a.index)!, cells.get(b.index)!, sort.direction));
  }, [rows, all, sort]);

  const numeric = (column: ResultField) => NUMERIC.has(column.kind) && !column.redacted;
  const tableColumns: DataTableColumn<TableRow>[] = columns.map((column) => ({
    key: column.key,
    header: column.label,
    sortable: !column.redacted,
    numeric: numeric(column),
    // A long header wraps, so a column is as wide as its values.
    headerClassName: cn("!whitespace-normal leading-tight", numeric(column) ? "[&_button]:text-right" : "[&_button]:text-left"),
    // An id is copied, not read: truncated, with the whole value in its title.
    className: cn("truncate [&>button]:block [&>button]:truncate", column.kind === "id" && column.name !== "id" ? "max-w-[8rem]" : "max-w-[14rem]"),
    render: (_value, { row }) => <ResultValue field={column} row={row} />,
  }));

  const actions = rows.length > 0 && (
    <>
      {all.length > 1 && (
        <ColumnPicker
          columns={all.map((column) => ({ name: column.key, label: column.label }))}
          visible={columns.map((column) => column.key)}
          onChange={(keys) => setChosen(keys ?? all.map((column) => column.key))}
        />
      )}
      <Button
        variant="ghost"
        size="sm"
        leftIcon={<Download />}
        onClick={() => downloadCsv(`${csvName}.csv`, resultCsv(all, sorted.map((d) => d.row)))}
        title="Every column of the rows loaded"
        data-testid="admin-result-csv"
      >
        <span>
          <span className="max-sm:hidden">Download </span>CSV
        </span>
      </Button>
    </>
  );
  const meta = (
    <>
      {rows.length.toLocaleString("en-US")}
      {open && rows.length > 0 && " · select a row for its actions"}
      {said.length > 0 && <span data-testid="admin-result-constant"> · on every row: {said.map((c) => `${c.column.label} ${c.text || "empty"}`).join(", ")}</span>}
    </>
  );
  const table = (
    <div ref={frame} className={cn(columns.length > 8 && "[&_td]:px-2.5 [&_th]:px-2.5")}>
      <DataTable<TableRow>
        columns={tableColumns}
        data={sorted}
        flush
        compact={nested}
        onSort={(key, direction) => setSort({ key, direction })}
        getRowKey={(d) => d.index}
        getRowAction={open && ((d) => () => open.onOpen(d.index))}
        getRowLabel={open && ((d) => open.label(d.row))}
        getRowProps={(d) => (open?.index === d.index ? { className: "bg-accent-surface", "aria-current": "true" } : {})}
        emptyMessage="None"
        ariaLabel={label}
      />
    </div>
  );

  if (nested) {
    return (
      <section className="min-w-0 space-y-2" aria-label={label} data-testid={testId}>
        <div className="flex flex-wrap items-center gap-2">
          <h4 className="text-meta font-medium text-ink">{title}</h4>
          <span className="text-meta text-ink-muted">{meta}</span>
          <div className="ml-auto flex items-center gap-2">{actions}</div>
        </div>
        <div className="overflow-hidden rounded-lg border border-border">{table}</div>
      </section>
    );
  }
  return (
    <ConsoleSection title={title} meta={meta} actions={actions || undefined} flush testId={testId}>
      {table}
      {footer}
    </ConsoleSection>
  );
}
