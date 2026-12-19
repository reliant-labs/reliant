// Copyright (c) 2026 Reliant Labs

/**
 * The Activity page's filters as URL state, free of React: which events of
 * the audit log a link shows, so a view is shareable. They sit beside the
 * console's own keys (`env`, and on a page across several apps `projects`,
 * `group`, `only`, `range`), which this model never reads or drops.
 *
 *   q          free text                        ListActivity query
 *   actor      an actor's id                    actor_id
 *   actorKind  user | machine | system          actor_kind
 *   verb       verb tokens ("promote"), any of  verbs (and verb, when one)
 *   kind       target kinds ("release"), any of target_kinds (and target_kind, when one)
 *   target     one object of that kind          target_id
 *   via        console | cli | ci | api | …     via
 *   period     1h | 24h | 7d | 30d              scope.time_range.relative
 *   from, to   ISO instants (a custom range)    scope.time_range.start / end
 *
 * `verb` and `kind` are lists; one value is written bare (`verb=promote`, as
 * links from before multi-select read), several as the router's JSON list.
 *
 * Every filter is sent to the server (an audit log is never filtered on the
 * client: a page of rows is not the log). A period is RELATIVE, so a shared
 * "last 7 days" link means the 7 days before it is opened; a custom range is
 * absolute. The time key is `period`, not `range`: `range` is the console's
 * telemetry window (1h by default), and the audit log's default is all time.
 *
 * The pickers' values and counts come from ListActivityFacets (serverFacets);
 * a control plane from before it gets the values of the events loaded so far
 * (mergeFacets), and a search narrowed to what it can apply (supportedSearch).
 */

import { relativeWindow } from "@/services/controlPlane/observability/api";
import {
  ACTIVITY_FACET_CAP,
  ACTIVITY_QUERY_MAX,
  type ActivityEvent,
  type ActivityFacetCounts,
  type ActivityFilters,
  type ActivityValueCount,
} from "@/services/controlPlane/observability/activityApi";
import { RANGE_LABELS, rangeMs } from "@/services/controlPlane/observability/window";

import { targetKindLabel, verbLabel, viaLabel } from "./activityText";

export const ACTIVITY_PERIODS = ["1h", "24h", "7d", "30d"] as const;
export type ActivityPeriod = (typeof ACTIVITY_PERIODS)[number];

export const PERIOD_LABEL: Record<ActivityPeriod, string> = {
  "1h": RANGE_LABELS["1h"],
  "24h": RANGE_LABELS["24h"],
  "7d": RANGE_LABELS["7d"],
  "30d": RANGE_LABELS["30d"],
};

export const ACTOR_KINDS = ["user", "machine", "system"] as const;
export type ActorKindParam = (typeof ACTOR_KINDS)[number];

/** The channels the server records (ActivityEvent.via). */
export const ACTIVITY_VIAS = ["console", "cli", "ci", "api", "reliant"] as const;

export interface ActivitySearch {
  /** Free text, trimmed. May be longer than the server takes: activityQueryError says so, and nothing is read. */
  q?: string;
  actor?: string;
  actorKind?: ActorKindParam;
  /** Any of these verbs. */
  verb?: string[];
  /** Any of these target kinds. */
  kind?: string[];
  target?: string;
  via?: string;
  period?: ActivityPeriod;
  /** A custom range's bounds, ISO instants; either may be open. Never with `period`. */
  from?: string;
  to?: string;
}

export const ACTIVITY_SEARCH_KEYS = ["q", "actor", "actorKind", "verb", "kind", "target", "via", "period", "from", "to"] as const satisfies readonly (keyof ActivitySearch)[];

/** ListActivityRequest's max_len for each text filter: a longer value is refused by the server, so it is not one. */
const MAX_LEN = { actor: 256, verb: 64, kind: 64, target: 256, via: 32 } as const;

/** ListActivityRequest's max_items for `verbs` and `target_kinds`. */
export const MAX_LIST = 20;

/**
 * The longest free text the URL keeps. Past ACTIVITY_QUERY_MAX the server
 * refuses it, but the page keeps it to say so (activityQueryError) rather
 * than drop it and show the unsearched log as if it matched.
 */
const MAX_Q_KEPT = 10_000;

/**
 * A URL value as text. The router parses search values as JSON, so an id
 * of digits arrives as a number.
 */
function text(value: unknown, max: number): string | undefined {
  const s = typeof value === "number" && Number.isFinite(value) ? String(value) : typeof value === "string" ? value.trim() : "";
  return s && s.length <= max ? s : undefined;
}

/**
 * A list from the URL: one value (a link from before multi-select, or a
 * one-value list as withActivitySearch writes it) or the router's JSON list.
 * A value that does not fit is dropped, as are repeats and any past MAX_LIST.
 */
function list(value: unknown, max: number): string[] | undefined {
  const values = Array.isArray(value) ? value : [value];
  const out: string[] = [];
  for (const v of values) {
    const s = text(v, max);
    if (s && !out.includes(s) && out.length < MAX_LIST) out.push(s);
  }
  return out.length ? out : undefined;
}

/** A list as the URL spells it: one value bare, several as a list. */
const listParam = (values: string[] | undefined) => (values && values.length === 1 ? values[0] : values);

/** An instant from the URL: an ISO string (or epoch ms), as the ISO string it names. */
function instant(value: unknown): string | undefined {
  const ms = typeof value === "number" ? value : typeof value === "string" && value.trim() ? Date.parse(value) : NaN;
  return Number.isFinite(ms) ? isoInstant(ms) : undefined;
}

/** An instant as the URL spells it: ISO, to the second, UTC ("2026-11-18T15:30:00Z"). */
export function isoInstant(ms: number): string {
  return new Date(ms).toISOString().replace(/\.\d{3}Z$/, "Z");
}

/** The ActivitySearch keys of a raw search object; a value that does not fit is absent. */
export function pickActivitySearch(raw: Record<string, unknown>): ActivitySearch {
  const out: ActivitySearch = {};
  const q = text(raw.q, MAX_Q_KEPT);
  if (q) out.q = q;
  const actor = text(raw.actor, MAX_LEN.actor);
  if (actor) out.actor = actor;
  if ((ACTOR_KINDS as readonly unknown[]).includes(raw.actorKind)) out.actorKind = raw.actorKind as ActorKindParam;
  const verb = list(raw.verb, MAX_LEN.verb);
  if (verb) out.verb = verb;
  const kind = list(raw.kind, MAX_LEN.kind);
  if (kind) out.kind = kind;
  const target = text(raw.target, MAX_LEN.target);
  if (target) out.target = target;
  const via = text(raw.via, MAX_LEN.via);
  if (via) out.via = via;
  if ((ACTIVITY_PERIODS as readonly unknown[]).includes(raw.period)) {
    out.period = raw.period as ActivityPeriod;
    return out;
  }
  const from = instant(raw.from);
  const to = instant(raw.to);
  // An empty or inverted range is no range.
  if (from && to && Date.parse(from) >= Date.parse(to)) return out;
  if (from) out.from = from;
  if (to) out.to = to;
  return out;
}

/** The search as the router writes it: the console's own keys kept, every filter key replaced by `next`'s. */
export function withActivitySearch(prev: Record<string, unknown>, next: ActivitySearch): Record<string, unknown> {
  const out: Record<string, unknown> = { ...prev };
  for (const key of ACTIVITY_SEARCH_KEYS) delete out[key];
  for (const key of ACTIVITY_SEARCH_KEYS) {
    const value = key === "verb" || key === "kind" ? listParam(next[key]?.length ? next[key] : undefined) : next[key];
    if (value !== undefined && value !== "") out[key] = value;
  }
  return out;
}

/**
 * Why the search's free text cannot be sent, or null: the server takes at
 * most ACTIVITY_QUERY_MAX characters (it counts code points, as this does).
 */
export function activityQueryError(q: string | undefined): string | null {
  const length = q ? [...q.trim()].length : 0;
  return length > ACTIVITY_QUERY_MAX
    ? `A search can be at most ${ACTIVITY_QUERY_MAX} characters; this one is ${length.toLocaleString()}. Shorten it to search.`
    : null;
}

/** Whether the search narrows by time (a period or a custom range). */
export function hasTimeFilter(search: ActivitySearch): boolean {
  return !!(search.period || search.from || search.to);
}

/** How many filters are set; the time window counts once, and so does a list. */
export function activityFilterCount(search: ActivitySearch): number {
  const keyed = (["q", "actor", "actorKind", "verb", "kind", "target", "via"] as const).filter((key) => search[key] !== undefined && search[key]!.length !== 0).length;
  return keyed + (hasTimeFilter(search) ? 1 : 0);
}

/**
 * The request's filters (ListActivity's fields and the scope's time range)
 * for the search. A list of one is also sent in the single-value field
 * (`verb`, `target_kind`), which every control plane applies; the server ANDs
 * the two, so a newer one reads the same filter twice.
 */
export function activityFilters(search: ActivitySearch): ActivityFilters {
  const filters: ActivityFilters = {};
  if (search.q) filters.query = search.q;
  if (search.actor) filters.actorId = search.actor;
  if (search.actorKind) filters.actorKind = search.actorKind;
  if (search.verb?.length) {
    filters.verbs = search.verb;
    if (search.verb.length === 1) filters.verb = search.verb[0];
  }
  if (search.kind?.length) {
    filters.targetKinds = search.kind;
    if (search.kind.length === 1) filters.targetKind = search.kind[0];
  }
  if (search.target) filters.targetId = search.target;
  if (search.via) filters.via = search.via;
  if (search.period) filters.window = relativeWindow(rangeMs(search.period));
  else if (search.from || search.to) {
    filters.window = {
      ...(search.from ? { startMs: Date.parse(search.from) } : {}),
      ...(search.to ? { endMs: Date.parse(search.to) } : {}),
    };
  }
  return filters;
}

/** What a click on a row's part filters by. */
export type ActivityRowPart = "actor" | "verb" | "target";

/**
 * The search with a row's actor, verb or target added: the click-to-filter
 * of the feed. An actor replaces an actor kind (one person is narrower than
 * "people"); a target sets its kind and, when it names one, the object.
 */
export function filterByEvent(search: ActivitySearch, part: ActivityRowPart, event: ActivityEvent): ActivitySearch {
  switch (part) {
    case "actor":
      if (event.actor.id) return { ...search, actor: event.actor.id, actorKind: undefined };
      return event.actor.kind === "unknown" ? search : { ...search, actor: undefined, actorKind: event.actor.kind };
    case "verb":
      return event.verb ? { ...search, verb: [event.verb] } : search;
    case "target":
      return event.target.kind ? { ...search, kind: [event.target.kind], target: event.target.id || undefined } : search;
  }
}

/** A custom range to start from when one is picked: the 24 hours before `now`, to the minute. */
export function defaultCustomRange(now: number): Pick<ActivitySearch, "from" | "to"> {
  const end = Math.ceil(now / 60_000) * 60_000;
  return { from: isoInstant(end - rangeMs("24h")), to: isoInstant(end) };
}

/**
 * What a control plane from before search applies of the search (it ignores
 * the fields it does not know: `query`, `verbs`, `target_kinds`): the search
 * without free text and without a list of several, and what was left out, so
 * the page never shows an unsearched log as matching. A list of one stays: it
 * is also sent in the single-value field every control plane reads.
 */
export function supportedSearch(search: ActivitySearch): { search: ActivitySearch; dropped: string[] } {
  const out = { ...search };
  const dropped: string[] = [];
  if (out.q) {
    dropped.push("search");
    delete out.q;
  }
  if (out.verb && out.verb.length > 1) {
    dropped.push("several actions");
    delete out.verb;
  }
  if (out.kind && out.kind.length > 1) {
    dropped.push("several object types");
    delete out.kind;
    delete out.target;
  }
  return { search: out, dropped };
}

/** A picker's dimension. */
export type FacetDimension = "actor" | "verb" | "kind" | "via";

/**
 * The search a picker's values are counted over: every filter but its own,
 * so a picker offers each value the rest of the search leaves (picking one
 * action does not take the others out of the Action picker). An object is of
 * its kind, so the kind's picker drops the object too.
 */
export function facetSearch(search: ActivitySearch, dimension: FacetDimension): ActivitySearch {
  switch (dimension) {
    case "actor":
      return { ...search, actor: undefined, actorKind: undefined };
    case "verb":
      return { ...search, verb: undefined };
    case "kind":
      return { ...search, kind: undefined, target: undefined };
    case "via":
      return { ...search, via: undefined };
  }
}

// ── The pickers' values ─────────────────────────────────────────────────────

/** An actor a picker offers: the name an event or the server gave it, and how many events are theirs (unset: not counted). */
export interface FacetActor {
  name: string;
  kind?: ActorKindParam | "unknown";
  count?: number;
}

/**
 * What the pickers offer: the actors, verbs, target kinds and vias, each
 * with its count when the server counted it (ListActivityFacets), and which
 * pickers it cut at ACTIVITY_FACET_CAP. `vias` null: the closed set of
 * channels (the loaded-row fallback, which does not count).
 */
export interface ActivityFacets {
  /** By id. */
  actors: ReadonlyMap<string, FacetActor>;
  verbs: ReadonlyMap<string, number | undefined>;
  kinds: ReadonlyMap<string, number | undefined>;
  vias: ReadonlyMap<string, number | undefined> | null;
  /** The pickers whose list the server cut: "Showing the top 100". */
  truncated: ReadonlySet<FacetDimension>;
}

export const NO_FACETS: ActivityFacets = { actors: new Map(), verbs: new Map(), kinds: new Map(), vias: null, truncated: new Set() };

/**
 * `prev` with what `events` add (a control plane without ListActivityFacets:
 * the values of the rows loaded so far, uncounted). The same object when they
 * add nothing, so a page can keep it in state across filters: picking an
 * actor does not take the others out of the picker.
 */
export function mergeFacets(prev: ActivityFacets, events: readonly ActivityEvent[]): ActivityFacets {
  let actors: Map<string, FacetActor> | null = null;
  let verbs: Map<string, number | undefined> | null = null;
  let kinds: Map<string, number | undefined> | null = null;
  for (const e of events) {
    if (e.actor.id && !(actors ?? prev.actors).has(e.actor.id)) (actors ??= new Map(prev.actors)).set(e.actor.id, { name: e.actor.name || e.actor.id, kind: e.actor.kind });
    if (e.verb && !(verbs ?? prev.verbs).has(e.verb)) (verbs ??= new Map(prev.verbs)).set(e.verb, undefined);
    if (e.target.kind && !(kinds ?? prev.kinds).has(e.target.kind)) (kinds ??= new Map(prev.kinds)).set(e.target.kind, undefined);
  }
  return actors || verbs || kinds ? { ...prev, actors: actors ?? prev.actors, verbs: verbs ?? prev.verbs, kinds: kinds ?? prev.kinds } : prev;
}

/** Whether a facet list was cut: the response says one was, and this one is full. */
const cut = (counts: ActivityFacetCounts, length: number) => counts.truncated && length >= ACTIVITY_FACET_CAP;

/**
 * The pickers from ListActivityFacets, one answer per picker (each counted
 * over facetSearch's search for it). Several answers for one picker (one per
 * app of a page across several apps) are merged by value; their counts are
 * kept only when `exact` (one answer each): each app's feed carries the
 * org-wide events too, so summing would count those once per app.
 */
export function serverFacets(byDimension: Record<FacetDimension, readonly ActivityFacetCounts[]>, exact = true): ActivityFacets {
  const values = (lists: readonly (readonly ActivityValueCount[])[]) => {
    const out = new Map<string, number | undefined>();
    for (const l of lists) for (const v of l) out.set(v.value, exact ? v.count : undefined);
    return out;
  };
  const actors = new Map<string, FacetActor>();
  for (const answer of byDimension.actor) {
    for (const a of answer.actors) actors.set(a.id, { name: a.name, kind: a.kind, count: exact ? a.count : undefined });
  }
  const truncated = new Set<FacetDimension>();
  if (byDimension.actor.some((c) => cut(c, c.actors.length))) truncated.add("actor");
  if (byDimension.verb.some((c) => cut(c, c.verbs.length))) truncated.add("verb");
  if (byDimension.kind.some((c) => cut(c, c.targetKinds.length))) truncated.add("kind");
  if (byDimension.via.some((c) => cut(c, c.vias.length))) truncated.add("via");
  return {
    actors,
    verbs: values(byDimension.verb.map((c) => c.verbs)),
    kinds: values(byDimension.kind.map((c) => c.targetKinds)),
    vias: values(byDimension.via.map((c) => c.vias)),
    truncated,
  };
}

export interface FacetOption {
  value: string;
  label: string;
  /** How many events carry it; unset when not counted. */
  count?: number;
}

/** Most events first when counted, then by label. */
const byCountThenLabel = (a: FacetOption, b: FacetOption) => (b.count ?? -1) - (a.count ?? -1) || a.label.localeCompare(b.label);

/** A picker's options: the offered values, and the URL's values the facets do not hold (a shared link). */
function optionsOf(values: ReadonlyMap<string, number | undefined>, selected: readonly string[] | undefined, label: (value: string) => string): FacetOption[] {
  const out = new Map<string, FacetOption>();
  for (const [value, count] of values) out.set(value, { value, label: label(value), ...(count !== undefined ? { count } : {}) });
  for (const value of selected ?? []) if (!out.has(value)) out.set(value, { value, label: label(value) });
  return [...out.values()].sort(byCountThenLabel);
}

/** An actor-kind option's value in the Actor picker (an actor id never has this prefix's shape: ids are opaque, kinds are three). */
export const ACTOR_KIND_OPTION = (kind: ActorKindParam) => `kind:${kind}`;

const ACTOR_KIND_LABEL: Record<ActorKindParam, string> = { user: "People", machine: "Machines and CI", system: "Reliant" };

/**
 * The Actor picker: every person, every machine, Reliant itself, then each
 * actor offered. Its value is the actor, else the kind. A kind is counted as
 * its actors' sum when every actor was counted and none was cut.
 */
export function actorMenu(facets: ActivityFacets, search: ActivitySearch): { value: string | undefined; options: FacetOption[] } {
  const all = [...facets.actors.values()];
  const counted = all.length > 0 && all.every((a) => a.count !== undefined) && !facets.truncated.has("actor");
  const kinds = ACTOR_KINDS.map((kind) => {
    const sum = all.filter((a) => a.kind === kind).reduce((n, a) => n + (a.count ?? 0), 0);
    return { value: ACTOR_KIND_OPTION(kind), label: ACTOR_KIND_LABEL[kind], ...(counted ? { count: sum } : {}) };
  });
  const values = new Map([...facets.actors].map(([id, a]) => [id, a.count]));
  const actors = optionsOf(values, search.actor ? [search.actor] : undefined, (id) => facets.actors.get(id)?.name ?? id);
  return { value: search.actor ?? (search.actorKind ? ACTOR_KIND_OPTION(search.actorKind) : undefined), options: [...kinds, ...actors] };
}

/** The search with the Actor picker's choice: an actor id, a kind option, or nothing. */
export function withActor(search: ActivitySearch, value: string | undefined): ActivitySearch {
  const kind = ACTOR_KINDS.find((k) => ACTOR_KIND_OPTION(k) === value);
  if (kind) return { ...search, actor: undefined, actorKind: kind };
  return { ...search, actor: value, actorKind: undefined };
}

export function verbOptions(facets: ActivityFacets, search: ActivitySearch): FacetOption[] {
  return optionsOf(facets.verbs, search.verb, verbLabel);
}

export function kindOptions(facets: ActivityFacets, search: ActivitySearch): FacetOption[] {
  return optionsOf(facets.kinds, search.kind, targetKindLabel);
}

/** Via: the channels the server counted, or (uncounted) the closed set it records; plus the URL's when it names another. */
export function viaOptions(facets: ActivityFacets, search: ActivitySearch): FacetOption[] {
  if (facets.vias) return optionsOf(facets.vias, search.via ? [search.via] : undefined, viaLabel);
  const values: string[] = [...ACTIVITY_VIAS];
  if (search.via && !values.includes(search.via)) values.push(search.via);
  return values.map((value) => ({ value, label: viaLabel(value) }));
}
