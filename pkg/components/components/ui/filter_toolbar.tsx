import React from "react";

import DropdownMenu from "./dropdown_menu";

/**
 * FilterBar: the one toolbar a list filters with. A search box first, then
 * chips, then "Clear filters", all on one 32px row:
 *
 *   <FilterBar label="Filter services" active={n} onClear={clear}>
 *     <FilterSearch value={q} onChange={setQ} placeholder="Filter services" />
 *     <FilterChip on={attention} count={2} onClick={toggle}>Needs attention</FilterChip>
 *     <FilterMenu label="Kind" value={kind} options={[{ value, label, count }]} onChange={setKind} />
 *     <FilterMultiMenu label="Action" values={verbs} options={...} onChange={setVerbs} />
 *   </FilterBar>
 *
 * WHY ITS OWN COMPONENT. Each list drew its own chips, copy-pasted, with
 * a muted label and an active state that was only a darker grey border.
 * Readers could not tell a set filter from an unset one. Here:
 *
 * - the label is ink, not muted: a filter is a control, not a caption;
 * - a SET filter is filled with the accent tint (border, background and
 *   text), so the state reads at a glance;
 * - a chip can say how many rows it keeps (`count`), and a menu's options say
 *   theirs, so the reader knows what a click will do before making it;
 * - "Clear filters" names how many filters are set.
 *
 * Every control is the same field: 32px tall (h-8), rounded-md, the control
 * edge (the strong border token), the surface fill, text-sm, a muted placeholder and
 * the one focus ring (`ring-2 ring-accent`). The search icon sits 10px in, and
 * the text starts 32px in, as in every other field of the library. So the bar
 * never wraps a control onto a half line, and a chip, a menu and the search
 * box read as one family. Self-contained, like the rest of the library: no app
 * hooks, no icon library.
 *
 * Its own file beside filter_bar.tsx, which is the config-driven bar the
 * generated list pages render (`filters`, `values`, `onFilterChange`); this one
 * is composed from its children.
 */

const BASE =
  "inline-flex h-8 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-md border px-2.5 text-sm transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent";

/** The two states: an unset filter is a plain control, a set one is filled with the accent tint. */
export function filterChipClass(on: boolean): string {
  return `${BASE} ${on ? "border-accent-border bg-accent-surface font-medium text-accent-ink" : "border-border-strong bg-surface text-ink hover:border-ink-muted hover:bg-surface-muted"}`;
}

function Count({ value, on }: { value: number; on: boolean }) {
  return (
    <span
      aria-hidden="true"
      className={`min-w-[1.25rem] rounded-full px-1.5 text-center text-[11px] leading-4 tabular-nums ${on ? "bg-accent-border text-accent-ink" : "bg-surface-muted text-ink-muted"}`}
    >
      {value.toLocaleString()}
    </span>
  );
}

const Chevron = () => (
  <svg viewBox="0 0 12 12" className="h-3 w-3 opacity-70" aria-hidden="true">
    <path
      d="M3 4.5 6 7.5 9 4.5"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
      strokeLinejoin="round"
    />
  </svg>
);

const Cross = () => (
  <svg viewBox="0 0 12 12" className="h-3 w-3" aria-hidden="true">
    <path
      d="M3.5 3.5 8.5 8.5M8.5 3.5 3.5 8.5"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.5"
      strokeLinecap="round"
    />
  </svg>
);

export interface FilterBarProps {
  /** What the bar filters, for the group's accessible name ("Filter services"). */
  label: string;
  /** How many filters are set; above zero, a "Clear filters" button ends the bar. */
  active?: number;
  onClear?: () => void;
  /** Right-aligned at the end of the row: a group-by, a time range. */
  trailing?: React.ReactNode;
  className?: string;
  testId?: string;
  children: React.ReactNode;
}

export function FilterBar({
  label,
  active = 0,
  onClear,
  trailing,
  className,
  testId,
  children,
}: FilterBarProps) {
  return (
    <div
      role="group"
      aria-label={label}
      className={`flex flex-wrap items-center gap-2 ${className ?? ""}`}
      data-testid={testId}
    >
      {children}
      {active > 0 && onClear && (
        <button
          type="button"
          onClick={onClear}
          className="inline-flex h-8 items-center gap-1 rounded-md px-2 text-sm font-medium text-accent-ink hover:bg-accent-surface focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent"
          data-testid={testId ? `${testId}-clear` : undefined}
        >
          Clear filters
          <span className="tabular-nums text-ink-muted">· {active}</span>
        </button>
      )}
      {trailing && <div className="ml-auto flex flex-wrap items-center gap-2">{trailing}</div>}
    </div>
  );
}

export interface FilterSearchProps {
  value: string;
  onChange: (value: string) => void;
  placeholder: string;
  /** The accessible name; default the placeholder. */
  label?: string;
  testId?: string;
  className?: string;
}

/** The bar's search box: the same height as a chip, filled while it holds text. */
export function FilterSearch({
  value,
  onChange,
  placeholder,
  label,
  testId,
  className,
}: FilterSearchProps) {
  return (
    <label
      className={`flex h-8 w-full items-center gap-2 rounded-md border bg-surface px-2.5 text-ink-subtle transition-colors focus-within:ring-2 focus-within:ring-accent sm:w-auto sm:min-w-56 ${value ? "border-accent-border" : "border-border-strong hover:border-ink-muted"} ${className ?? ""}`}
    >
      <svg viewBox="0 0 16 16" className="h-3.5 w-3.5 shrink-0" aria-hidden="true">
        <circle cx="7" cy="7" r="4.5" fill="none" stroke="currentColor" strokeWidth="1.5" />
        <path d="m10.5 10.5 3 3" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
      </svg>
      <span className="sr-only">{label ?? placeholder}</span>
      <input
        value={value}
        onChange={(event) => onChange(event.target.value)}
        placeholder={placeholder}
        className="min-w-0 flex-1 bg-transparent text-sm text-ink placeholder:text-ink-subtle focus:outline-none"
        data-testid={testId}
      />
    </label>
  );
}

export interface FilterChipProps {
  on: boolean;
  onClick: () => void;
  /** How many rows the filter keeps; shown as a badge. */
  count?: number;
  title?: string;
  testId?: string;
  children: React.ReactNode;
}

/** A toggle filter. */
export function FilterChip({ on, onClick, count, title, testId, children }: FilterChipProps) {
  return (
    <button
      type="button"
      onClick={onClick}
      aria-pressed={on}
      title={title}
      data-testid={testId}
      className={filterChipClass(on)}
    >
      {children}
      {count !== undefined && <Count value={count} on={on} />}
    </button>
  );
}

export interface FilterMenuOption {
  value: string;
  label: string;
  /** How many rows the option keeps. */
  count?: number;
}

export interface FilterMenuProps {
  /** The dimension: "Kind", "Author". Unset, the chip reads it alone; set, "Kind: StatefulSet". */
  label: string;
  value?: string;
  options: FilterMenuOption[];
  onChange: (value: string | undefined) => void;
  /** A line under the options: what the list leaves out ("Showing the top 100"). */
  note?: React.ReactNode;
  testId?: string;
}

/** The × that clears a set menu, joined to the right of its chip. */
const CLEAR_BUTTON =
  "inline-flex h-8 w-7 items-center justify-center rounded-r-md border border-l-0 border-accent-border bg-accent-surface text-accent-ink hover:bg-accent-border focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent";

function MenuNote({ children }: { children: React.ReactNode }) {
  return (
    <div className="mt-1 border-t border-border px-2 pb-1 pt-1.5 text-xs text-ink-muted">
      {children}
    </div>
  );
}

function OptionCount({ count }: { count?: number }) {
  if (count === undefined) return null;
  return (
    <span aria-hidden="true" className="text-xs tabular-nums text-ink-muted">
      {count.toLocaleString()}
    </span>
  );
}

/** A pick-one filter: a chip that opens its options. A set menu clears with its ×. */
export function FilterMenu({ label, value, options, onChange, note, testId }: FilterMenuProps) {
  const set = value !== undefined;
  const current = options.find((option) => option.value === value);

  return (
    <div className="inline-flex">
      <DropdownMenu
        label={label}
        align="left"
        menuClassName="max-h-80 overflow-y-auto"
        footer={note && <MenuNote>{note}</MenuNote>}
        groups={[
          {
            selection: "single",
            items: [
              {
                label: `Any ${label.toLowerCase()}`,
                checked: !set,
                onClick: () => onChange(undefined),
              },
              ...options.map((option) => ({
                label: option.label,
                checked: option.value === value,
                onClick: () => onChange(option.value),
                hint: <OptionCount count={option.count} />,
              })),
            ],
          },
        ]}
        trigger={(props) => (
          <button
            {...props}
            type="button"
            data-testid={testId}
            className={`${filterChipClass(set)} ${set ? "rounded-r-none border-r-0 pr-2" : ""}`}
          >
            {set ? (
              <>
                <span className="font-normal opacity-80">{label}:</span> {current?.label ?? value}
              </>
            ) : (
              label
            )}
            <Chevron />
          </button>
        )}
      />
      {set && (
        <button
          type="button"
          onClick={() => onChange(undefined)}
          aria-label={`Clear ${label.toLowerCase()} filter`}
          className={CLEAR_BUTTON}
          data-testid={testId ? `${testId}-clear` : undefined}
        >
          <Cross />
        </button>
      )}
    </div>
  );
}

export interface FilterMultiMenuProps {
  /** The dimension: "Action". Unset, the chip reads it alone; set, "Action: Promoted" or "Action: Promoted +2". */
  label: string;
  values: readonly string[];
  options: FilterMenuOption[];
  onChange: (values: string[]) => void;
  /** A line under the options: what the list leaves out ("Showing the top 100"). */
  note?: React.ReactNode;
  testId?: string;
}

/**
 * A pick-any filter: a chip that opens checkable options, staying open while
 * they are toggled. It keeps any of the checked values; a set menu clears
 * with its ×.
 */
export function FilterMultiMenu({
  label,
  values,
  options,
  onChange,
  note,
  testId,
}: FilterMultiMenuProps) {
  const set = values.length > 0;
  const first = set
    ? (options.find((option) => option.value === values[0])?.label ?? values[0])
    : "";
  const toggle = (value: string) =>
    onChange(values.includes(value) ? values.filter((v) => v !== value) : [...values, value]);

  return (
    <div className="inline-flex">
      <DropdownMenu
        label={label}
        align="left"
        menuClassName="max-h-80 overflow-y-auto"
        emptyMessage="Nothing to filter by"
        footer={note && <MenuNote>{note}</MenuNote>}
        groups={[
          {
            selection: "multiple",
            items: options.map((option) => ({
              label: option.label,
              checked: values.includes(option.value),
              keepOpen: true,
              onClick: () => toggle(option.value),
              hint: <OptionCount count={option.count} />,
            })),
          },
        ]}
        trigger={(props) => (
          <button
            {...props}
            type="button"
            data-testid={testId}
            className={`${filterChipClass(set)} ${set ? "rounded-r-none border-r-0 pr-2" : ""}`}
          >
            {set ? (
              <>
                <span className="font-normal opacity-80">{label}:</span> {first}
                {values.length > 1 && <span className="tabular-nums">+{values.length - 1}</span>}
              </>
            ) : (
              label
            )}
            <Chevron />
          </button>
        )}
      />
      {set && (
        <button
          type="button"
          onClick={() => onChange([])}
          aria-label={`Clear ${label.toLowerCase()} filter`}
          className={CLEAR_BUTTON}
          data-testid={testId ? `${testId}-clear` : undefined}
        >
          <Cross />
        </button>
      )}
    </div>
  );
}

export default FilterBar;
