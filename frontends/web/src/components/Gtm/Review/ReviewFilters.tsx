// Copyright (c) 2026 Reliant Labs

/**
 * In review's filters: type (the item's format), campaign and channel, kept in
 * the URL (`?format=`, `?campaign=`, `?channel=`). The page holds every item in
 * review, so they narrow what is on screen and read nothing.
 *
 * A filter offers only what is in review, each with how many the other filters
 * leave of it, and is not drawn when there is one thing to pick. A choice that
 * is no longer in review (a bookmark, the last one approved) stays selected, at
 * 0, so the person sees why the list is empty.
 */

import { useNavigate, useSearch } from "@tanstack/react-router";

import Button from "@/components/forge-ui/button";
import type { GtmCampaign, GtmChannel, GtmItem } from "@/gen/reliant/v1/gtm_pb";

import { formatLabel, ITEM_FORMATS } from "../shared/ui";

/** On a phone they share the row, two to a line, whatever the longest campaign name. */
const FILTER =
  "h-8 min-w-36 flex-1 basis-0 rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring sm:max-w-64 sm:min-w-0 sm:flex-none sm:basis-auto";

/** The value for an item with no campaign or no channel; no id is spelled so. */
const NONE = "none";

type FilterKey = "format" | "campaign" | "channel";
const FILTER_KEYS: FilterKey[] = ["format", "campaign", "channel"];

export type ReviewFilterValues = Record<FilterKey, string>;

const valueOf: Record<FilterKey, (item: GtmItem) => string> = {
  format: (i) => String(i.format),
  campaign: (i) => i.campaignId || NONE,
  channel: (i) => i.channelId || NONE,
};

/** The items every filter keeps; `except` leaves one filter out, to count its own options. */
function narrow(items: readonly GtmItem[], values: ReviewFilterValues, except?: FilterKey): GtmItem[] {
  return items.filter((i) => FILTER_KEYS.every((key) => key === except || !values[key] || valueOf[key](i) === values[key]));
}

export function useReviewFilters(items: readonly GtmItem[]) {
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  // The router reads `?format=2` as a number.
  const read = (key: FilterKey) => (typeof search[key] === "string" || typeof search[key] === "number" ? String(search[key]) : "");
  const values: ReviewFilterValues = { format: read("format"), campaign: read("campaign"), channel: read("channel") };
  const set = (next: Partial<ReviewFilterValues>) =>
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, ...Object.fromEntries(Object.entries(next).map(([key, value]) => [key, value || undefined])) }),
    } as never);
  return {
    values,
    shown: narrow(items, values),
    active: FILTER_KEYS.filter((key) => values[key]).length,
    set,
    clear: () => set({ format: "", campaign: "", channel: "" }),
  };
}

interface ReviewFiltersProps {
  items: readonly GtmItem[];
  filters: ReturnType<typeof useReviewFilters>;
  campaigns: readonly GtmCampaign[];
  channels: readonly GtmChannel[];
}

export function ReviewFilters({ items, filters, campaigns, channels }: ReviewFiltersProps) {
  const { values, active, set, clear } = filters;
  const byName = (rows: readonly { id: string; name: string }[]) => [...rows].sort((a, b) => a.name.localeCompare(b.name)).map((r) => ({ id: r.id, label: r.name }));
  const selects: { key: FilterKey; label: string; any: string; known: { id: string; label: string }[]; unknown: string }[] = [
    { key: "format", label: "Type", any: "All types", known: ITEM_FORMATS.map((f) => ({ id: String(f), label: formatLabel(f) })), unknown: "Another type" },
    { key: "campaign", label: "Campaign", any: "All campaigns", known: [...byName(campaigns), { id: NONE, label: "No campaign" }], unknown: "Another campaign" },
    { key: "channel", label: "Channel", any: "All channels", known: [...byName(channels), { id: NONE, label: "No channel" }], unknown: "Another channel" },
  ];
  const drawn = selects.flatMap(({ key, known, ...rest }) => {
    const present = new Set(items.map(valueOf[key]));
    if (values[key]) present.add(values[key]);
    if (present.size < 2 && !values[key]) return [];
    const left = narrow(items, values, key).map(valueOf[key]);
    const named = new Set(known.map((o) => o.id));
    // An id with no name here (a campaign past the page read) is still one to pick.
    const options = [...known.filter((o) => present.has(o.id)), ...[...present].filter((id) => !named.has(id)).map((id) => ({ id, label: rest.unknown }))];
    return [{ key, ...rest, options: options.map((o) => ({ ...o, count: left.filter((id) => id === o.id).length })) }];
  });
  if (drawn.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Filter what's in review">
      {drawn.map((s) => (
        <select key={s.key} aria-label={s.label} className={FILTER} value={values[s.key]} onChange={(e) => set({ [s.key]: e.target.value })}>
          <option value="">{s.any}</option>
          {s.options.map((o) => (
            <option key={o.id} value={o.id}>
              {o.label} ({o.count})
            </option>
          ))}
        </select>
      ))}
      {active > 0 && (
        <Button variant="ghost" size="sm" onClick={clear}>
          Clear filters ({active})
        </Button>
      )}
    </div>
  );
}
