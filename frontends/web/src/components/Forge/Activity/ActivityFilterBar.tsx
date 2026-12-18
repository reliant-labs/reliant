// Copyright (c) 2026 Reliant Labs

/**
 * The audit log's filter bar (the Activity page, one app or several): who,
 * what, to which kind of object, through what, and when. Every choice is URL
 * state (activityUrl-model.ts) and is sent to the server; this is layout.
 */

import { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import { FilterBar, FilterChip, FilterMenu, filterChipClass } from "@/components/forge-ui/filter_bar";
import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

import { targetKindLabel } from "./activityText";
import {
  ACTIVITY_PERIODS,
  activityFilterCount,
  activityFilters,
  actorMenu,
  defaultCustomRange,
  filterByEvent,
  isoInstant,
  kindOptions,
  mergeFacets,
  NO_FACETS,
  PERIOD_LABEL,
  pickActivitySearch,
  verbOptions,
  viaOptions,
  withActivitySearch,
  withActor,
  type ActivityFacets,
  type ActivityPeriod,
  type ActivityRowPart,
  type ActivitySearch,
} from "./activityUrl-model";

const CUSTOM = "custom";

const TIME_OPTIONS = [...ACTIVITY_PERIODS.map((period) => ({ value: period, label: PERIOD_LABEL[period] })), { value: CUSTOM, label: "Custom range" }];

/** The Activity page's filters from the URL, and how to change them (the console's keys stay). */
export function useActivitySearch() {
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickActivitySearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: ActivitySearch) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => withActivitySearch(prev, next), replace: true } as never),
    [navigate],
  );
  const filters = useMemo(() => activityFilters(search), [search]);
  const onFilter = useCallback((part: ActivityRowPart, event: ActivityEvent) => onSearch(filterByEvent(search, part, event)), [onSearch, search]);
  return { search, onSearch, filters, filtered: activityFilterCount(search) > 0, onFilter };
}

/**
 * The pickers' values: what the feed has shown since the scope (`resetKey`)
 * was opened, kept across filters, so narrowing to one actor leaves the
 * others in the picker. A facets read will replace this.
 */
export function useActivityFacets(events: readonly ActivityEvent[] | undefined, resetKey: string): ActivityFacets {
  const [kept, setKept] = useState({ key: resetKey, facets: NO_FACETS });
  const base = kept.key === resetKey ? kept.facets : NO_FACETS;
  const facets = useMemo(() => mergeFacets(base, events ?? []), [base, events]);
  useEffect(() => {
    if (kept.key !== resetKey || kept.facets !== facets) setKept({ key: resetKey, facets });
  }, [kept, resetKey, facets]);
  return facets;
}

/** An ISO instant as a datetime-local input's value, in the reader's time zone. */
function localInput(iso: string | undefined): string {
  if (!iso) return "";
  const d = new Date(Date.parse(iso));
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** A datetime-local input's value (the reader's time zone) as an ISO instant; empty: an open bound. */
function fromLocalInput(value: string): string | undefined {
  const ms = value ? new Date(value).getTime() : NaN;
  return Number.isFinite(ms) ? isoInstant(ms) : undefined;
}

export function ActivityFilterBar({
  search,
  onSearch,
  facets,
  testId = "activity-filters",
}: {
  search: ActivitySearch;
  onSearch: (next: ActivitySearch) => void;
  facets: ActivityFacets;
  testId?: string;
}) {
  const set = (patch: Partial<ActivitySearch>) => onSearch({ ...search, ...patch });
  const actor = actorMenu(facets, search);
  const custom = !search.period && !!(search.from || search.to);
  const time = search.period ?? (custom ? CUSTOM : undefined);
  const onTime = (value: string | undefined) => {
    if (value === CUSTOM) set({ period: undefined, ...(custom ? {} : defaultCustomRange(Date.now())) });
    else set({ period: value as ActivityPeriod | undefined, from: undefined, to: undefined });
  };
  return (
    <FilterBar label="Filter activity" active={activityFilterCount(search)} onClear={() => onSearch({})} testId={testId}>
      <FilterMenu label="Actor" value={actor.value} options={actor.options} onChange={(value) => onSearch(withActor(search, value))} testId={`${testId}-actor`} />
      <FilterMenu label="Action" value={search.verb} options={verbOptions(facets, search)} onChange={(verb) => set({ verb })} testId={`${testId}-verb`} />
      <FilterMenu
        label="Object type"
        value={search.kind}
        options={kindOptions(facets, search)}
        // One object is of one kind: clearing or changing the kind drops it.
        onChange={(kind) => set({ kind, target: undefined })}
        testId={`${testId}-kind`}
      />
      {search.target && (
        <FilterChip on onClick={() => set({ target: undefined })} title="Only this object. Click to show every one." testId={`${testId}-target`}>
          {search.kind ? `${targetKindLabel(search.kind)}: ` : ""}
          {search.target}
          <span aria-hidden="true">×</span>
        </FilterChip>
      )}
      <FilterMenu label="Via" value={search.via} options={viaOptions(search)} onChange={(via) => set({ via })} testId={`${testId}-via`} />
      <FilterMenu label="Time" value={time} options={TIME_OPTIONS} onChange={onTime} testId={`${testId}-time`} />
      {custom && (
        <span className="inline-flex items-center gap-1.5 text-sm text-ink-muted" data-testid={`${testId}-range`}>
          <input
            type="datetime-local"
            aria-label="From"
            value={localInput(search.from)}
            max={localInput(search.to) || undefined}
            onChange={(event) => set({ from: fromLocalInput(event.target.value) })}
            className={filterChipClass(!!search.from)}
            data-testid={`${testId}-from`}
          />
          to
          <input
            type="datetime-local"
            aria-label="To"
            value={localInput(search.to)}
            min={localInput(search.from) || undefined}
            onChange={(event) => set({ to: fromLocalInput(event.target.value) })}
            className={filterChipClass(!!search.to)}
            data-testid={`${testId}-to`}
          />
        </span>
      )}
    </FilterBar>
  );
}
