// Copyright (c) 2026 Reliant Labs

/**
 * The audit log's filter bar (the Activity page, one app or several): a
 * search, then who, what, to which kind of object, through what, and when.
 * Every choice is URL state (activityUrl-model.ts) and is sent to the
 * server; the pickers' values and counts are the server's
 * (ListActivityFacets). This is layout, and the hooks that read them.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import { FilterBar, FilterChip, FilterMenu, FilterMultiMenu, FilterSearch, filterChipClass } from "@/components/forge-ui/filter_bar";
import { isActivitySearchUnsupported, useActivityFacets } from "@/hooks/observability-queries";
import { ACTIVITY_FACET_CAP, type ActivityEvent, type ActivityFacetCounts, type ActivityFilters } from "@/services/controlPlane/observability/activityApi";
import type { DeliveryScope } from "@/services/controlPlane/observability/deliveryTypes";

import { targetKindLabel } from "./activityText";
import {
  ACTIVITY_PERIODS,
  activityFilterCount,
  activityFilters,
  activityQueryError,
  actorMenu,
  defaultCustomRange,
  facetSearch,
  filterByEvent,
  isoInstant,
  kindOptions,
  mergeFacets,
  NO_FACETS,
  PERIOD_LABEL,
  pickActivitySearch,
  serverFacets,
  supportedSearch,
  verbOptions,
  viaOptions,
  withActivitySearch,
  withActor,
  type ActivityFacets,
  type ActivityPeriod,
  type ActivityRowPart,
  type ActivitySearch,
  type FacetDimension,
} from "./activityUrl-model";

const CUSTOM = "custom";

const TIME_OPTIONS = [...ACTIVITY_PERIODS.map((period) => ({ value: period, label: PERIOD_LABEL[period] })), { value: CUSTOM, label: "Custom range" }];

/** How long typing rests before the search is sent. */
export const SEARCH_DEBOUNCE_MS = 300;

/** The Activity page's filters from the URL, and how to change them (the console's keys stay). */
export function useActivitySearch() {
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickActivitySearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: ActivitySearch) => void navigate({ to: ".", search: (prev: Record<string, unknown>) => withActivitySearch(prev, next), replace: true } as never),
    [navigate],
  );
  const onFilter = useCallback((part: ActivityRowPart, event: ActivityEvent) => onSearch(filterByEvent(search, part, event)), [onSearch, search]);
  return { search, onSearch, onFilter };
}

/**
 * Whether the control plane applies search: `full` once ListActivityFacets
 * answers, `legacy` when it is Unimplemented (a control plane from before
 * search ignores `query`, `verbs` and `target_kinds`), `pending` until one
 * of them is known.
 */
export type SearchSupport = "full" | "legacy" | "pending" | "error";

export function searchSupportMessage(support: SearchSupport): string | undefined {
  if (support === "pending") return "Checking search support…";
  if (support === "error") return "Could not verify search support. Try again.";
  return undefined;
}

const DIMENSIONS: readonly FacetDimension[] = ["actor", "verb", "kind", "via"];

/** One feed's facet reads: an answer per picker, and what they say of the server. */
export interface FeedFacets {
  answers: Record<FacetDimension, ActivityFacetCounts | undefined>;
  support: SearchSupport;
}

/**
 * The pickers' reads for one feed's scope: one ListActivityFacets per picker,
 * each over the search minus that picker's own filter (facetSearch), so a
 * picker offers every value the rest of the search leaves. With no picker
 * set the four requests are one (the query cache shares them). Not sent
 * while the free text is too long (the server would refuse it).
 */
export function useFeedFacets(scope: DeliveryScope | null, search: ActivitySearch): FeedFacets {
  const enabled = !activityQueryError(search.q);
  const actor = useActivityFacets(scope, activityFilters(facetSearch(search, "actor")), { enabled });
  const verb = useActivityFacets(scope, activityFilters(facetSearch(search, "verb")), { enabled });
  const kind = useActivityFacets(scope, activityFilters(facetSearch(search, "kind")), { enabled });
  const via = useActivityFacets(scope, activityFilters(facetSearch(search, "via")), { enabled });
  const reads = [actor, verb, kind, via];
  const support: SearchSupport = reads.some((read) => isActivitySearchUnsupported(read.error))
    ? "legacy"
    : reads.some((read) => read.data !== undefined)
      ? "full"
      : reads.some((read) => read.isError)
        ? "error"
        : "pending";
  return useMemo(
    () => ({ answers: { actor: actor.data, verb: verb.data, kind: kind.data, via: via.data }, support }),
    [actor.data, verb.data, kind.data, via.data, support],
  );
}

/** Several feeds' support (a page across several apps): legacy when any feed's server is, full once one answers. */
export function combinedSupport(supports: readonly SearchSupport[]): SearchSupport {
  if (supports.includes("legacy")) return "legacy";
  if (supports.includes("error")) return "error";
  return supports.length > 0 && supports.every((support) => support === "full") ? "full" : "pending";
}

/**
 * The pickers: the server's facets when every picker has an answer, else the
 * values of the rows loaded so far (a control plane without facets, or the
 * first read still on its way). `exact`: one feed, so the counts are the
 * server's; across several apps the values merge uncounted (serverFacets).
 */
export function pickerFacets(feeds: readonly FeedFacets[], loaded: ActivityFacets): ActivityFacets {
  const answered = feeds.length > 0 && feeds.every((feed) => DIMENSIONS.every((d) => feed.answers[d]));
  if (!answered) return loaded;
  const by = (d: FacetDimension) => feeds.map((feed) => feed.answers[d]!);
  return serverFacets({ actor: by("actor"), verb: by("verb"), kind: by("kind"), via: by("via") }, feeds.length === 1);
}

/**
 * What the page sends and says for a search, given the server's support: a
 * control plane from before search gets only what it applies (the rest is
 * `dropped`, and said), so an unsearched log is never shown as matching.
 */
export function activitySearchView(search: ActivitySearch, support: SearchSupport) {
  const { search: applied, dropped } = support === "legacy" ? supportedSearch(search) : { search, dropped: [] as string[] };
  const needsSupport = supportedSearch(search).dropped.length > 0;
  const queryError = activityQueryError(applied.q) ?? (needsSupport ? searchSupportMessage(support) : undefined);
  const filters: ActivityFilters = activityFilters(applied);
  return { applied, dropped, queryError, filters, filtered: activityFilterCount(applied) > 0 };
}

/**
 * The pickers' fallback: what the feed has shown since the scope (`resetKey`)
 * was opened, kept across filters, so narrowing to one actor leaves the
 * others in the picker.
 */
export function useLoadedFacets(events: readonly ActivityEvent[] | undefined, resetKey: string): ActivityFacets {
  const [kept, setKept] = useState({ key: resetKey, facets: NO_FACETS });
  const base = kept.key === resetKey ? kept.facets : NO_FACETS;
  const facets = useMemo(() => mergeFacets(base, events ?? []), [base, events]);
  useEffect(() => {
    if (kept.key !== resetKey || kept.facets !== facets) setKept({ key: resetKey, facets });
  }, [kept, resetKey, facets]);
  return facets;
}

/**
 * A search box's text, sent `delayMs` after typing rests. The box keeps what
 * is typed (a trailing space included); `value` changing from outside (Clear
 * filters, a link) replaces it.
 */
export function useDebouncedText(value: string, onCommit: (next: string) => void, delayMs = SEARCH_DEBOUNCE_MS) {
  const [draft, setDraft] = useState(value);
  const [seen, setSeen] = useState(value);
  if (value !== seen) {
    setSeen(value);
    if (value !== draft.trim()) setDraft(value);
  }
  const commit = useRef(onCommit);
  useEffect(() => {
    commit.current = onCommit;
  });
  useEffect(() => {
    const next = draft.trim();
    if (next === value) return;
    const timer = setTimeout(() => commit.current(next), delayMs);
    return () => clearTimeout(timer);
  }, [draft, value, delayMs]);
  return [draft, setDraft] as const;
}

/** The debounced search box and, below the bar, why its text is not sent. */
export function ActivitySearchBox({ value, onCommit, placeholder = "Search activity", testId }: { value: string; onCommit: (q: string) => void; placeholder?: string; testId?: string }) {
  const [draft, setDraft] = useDebouncedText(value, onCommit);
  return (
    <FilterSearch
      value={draft}
      onChange={setDraft}
      placeholder={placeholder}
      label={`${placeholder}: people, actions, objects and details`}
      className="sm:min-w-64"
      testId={testId}
    />
  );
}

/** A too-long search, said where the results would be. */
export function ActivityQueryError({ message, testId }: { message: string; testId?: string }) {
  return (
    <p className="px-4 py-5 text-sm text-danger-ink" role="alert" data-testid={testId}>
      {message}
    </p>
  );
}

/** An older control plane: what of the URL's search it cannot apply, so the results are shown without it. */
export function ActivityDroppedNote({ dropped, testId }: { dropped: readonly string[]; testId?: string }) {
  if (dropped.length === 0) return null;
  return (
    <p className="text-meta text-ink-muted" role="status" data-testid={testId}>
      This control plane can't filter by {dropped.join(" or ")} yet, so these results are not narrowed by {dropped.length === 1 ? "it" : "them"}.
    </p>
  );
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

const TOP_NOTE = `Showing the top ${ACTIVITY_FACET_CAP}. Search to find others.`;

export function ActivityFilterBar({
  search,
  onSearch,
  facets,
  support,
  testId = "activity-filters",
}: {
  search: ActivitySearch;
  onSearch: (next: ActivitySearch) => void;
  facets: ActivityFacets;
  /** legacy: no search box, and one action and object type at a time (all an older control plane applies). */
  support: SearchSupport;
  testId?: string;
}) {
  const set = (patch: Partial<ActivitySearch>) => onSearch({ ...search, ...patch });
  const legacy = support === "legacy";
  const actor = actorMenu(facets, search);
  const custom = !search.period && !!(search.from || search.to);
  const time = search.period ?? (custom ? CUSTOM : undefined);
  const note = (d: FacetDimension) => (facets.truncated.has(d) ? TOP_NOTE : undefined);
  const onTime = (value: string | undefined) => {
    if (value === CUSTOM) set({ period: undefined, ...(custom ? {} : defaultCustomRange(Date.now())) });
    else set({ period: value as ActivityPeriod | undefined, from: undefined, to: undefined });
  };
  const one = (value: string | undefined) => (value ? [value] : undefined);
  return (
    <FilterBar label="Filter activity" active={activityFilterCount(search)} onClear={() => onSearch({})} testId={testId}>
      {!legacy && <ActivitySearchBox value={search.q ?? ""} onCommit={(q) => set({ q: q || undefined })} testId={`${testId}-q`} />}
      <FilterMenu label="Actor" value={actor.value} options={actor.options} note={note("actor")} onChange={(value) => onSearch(withActor(search, value))} testId={`${testId}-actor`} />
      {legacy ? (
        <FilterMenu label="Action" value={search.verb?.[0]} options={verbOptions(facets, search)} onChange={(verb) => set({ verb: one(verb) })} testId={`${testId}-verb`} />
      ) : (
        <FilterMultiMenu
          label="Action"
          values={search.verb ?? []}
          options={verbOptions(facets, search)}
          note={note("verb")}
          onChange={(verb) => set({ verb: verb.length ? verb : undefined })}
          testId={`${testId}-verb`}
        />
      )}
      {legacy ? (
        <FilterMenu
          label="Object type"
          value={search.kind?.[0]}
          options={kindOptions(facets, search)}
          // One object is of one kind: clearing or changing the kind drops it.
          onChange={(kind) => set({ kind: one(kind), target: undefined })}
          testId={`${testId}-kind`}
        />
      ) : (
        <FilterMultiMenu
          label="Object type"
          values={search.kind ?? []}
          options={kindOptions(facets, search)}
          note={note("kind")}
          // One object is of one kind: changing the kinds drops it.
          onChange={(kind) => set({ kind: kind.length ? kind : undefined, target: undefined })}
          testId={`${testId}-kind`}
        />
      )}
      {search.target && (
        <FilterChip on onClick={() => set({ target: undefined })} title="Only this object. Click to show every one." testId={`${testId}-target`}>
          {search.kind?.length === 1 ? `${targetKindLabel(search.kind[0]!)}: ` : ""}
          {search.target}
          <span aria-hidden="true">×</span>
        </FilterChip>
      )}
      <FilterMenu label="Via" value={search.via} options={viaOptions(facets, search)} note={note("via")} onChange={(via) => set({ via })} testId={`${testId}-via`} />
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
