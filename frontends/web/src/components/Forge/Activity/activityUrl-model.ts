// Copyright (c) 2026 Reliant Labs

/**
 * The Activity page's filters as URL state, free of React: which events of
 * the audit log a link shows, so a view is shareable. They sit beside the
 * console's own keys (`env`, and on a page across several apps `projects`,
 * `group`, `only`, `range`), which this model never reads or drops.
 *
 *   actor      an actor's id                    ListActivity actor_id
 *   actorKind  user | machine | system          actor_kind
 *   verb       a verb token ("promote")         verb
 *   kind       a target kind ("release")        target_kind
 *   target     one object of that kind          target_id
 *   via        console | cli | ci | api | …     via
 *   period     1h | 24h | 7d | 30d              scope.time_range.relative
 *   from, to   ISO instants (a custom range)    scope.time_range.start / end
 *
 * Every filter is sent to the server (an audit log is never filtered on the
 * client: a page of rows is not the log). A period is RELATIVE, so a shared
 * "last 7 days" link means the 7 days before it is opened; a custom range is
 * absolute. The time key is `period`, not `range`: `range` is the console's
 * telemetry window (1h by default), and the audit log's default is all time.
 *
 * The pickers' values come from the events loaded so far (mergeFacets) until
 * the server can list them (a facets read: the audit-search plan's backend
 * half).
 */

import { relativeWindow } from "@/services/controlPlane/observability/api";
import type { ActivityEvent, ActivityFilters } from "@/services/controlPlane/observability/activityApi";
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
  actor?: string;
  actorKind?: ActorKindParam;
  verb?: string;
  kind?: string;
  target?: string;
  via?: string;
  period?: ActivityPeriod;
  /** A custom range's bounds, ISO instants; either may be open. Never with `period`. */
  from?: string;
  to?: string;
}

export const ACTIVITY_SEARCH_KEYS = ["actor", "actorKind", "verb", "kind", "target", "via", "period", "from", "to"] as const satisfies readonly (keyof ActivitySearch)[];

/** ListActivityRequest's max_len for each text filter: a longer value is refused by the server, so it is not one. */
const MAX_LEN = { actor: 256, verb: 64, kind: 64, target: 256, via: 32 } as const;

/**
 * A URL value as text. The router parses search values as JSON, so an id
 * of digits arrives as a number.
 */
function text(value: unknown, max: number): string | undefined {
  const s = typeof value === "number" && Number.isFinite(value) ? String(value) : typeof value === "string" ? value.trim() : "";
  return s && s.length <= max ? s : undefined;
}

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
  const actor = text(raw.actor, MAX_LEN.actor);
  if (actor) out.actor = actor;
  if ((ACTOR_KINDS as readonly unknown[]).includes(raw.actorKind)) out.actorKind = raw.actorKind as ActorKindParam;
  const verb = text(raw.verb, MAX_LEN.verb);
  if (verb) out.verb = verb;
  const kind = text(raw.kind, MAX_LEN.kind);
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
  for (const key of ACTIVITY_SEARCH_KEYS) if (next[key] !== undefined) out[key] = next[key];
  return out;
}

/** Whether the search narrows by time (a period or a custom range). */
export function hasTimeFilter(search: ActivitySearch): boolean {
  return !!(search.period || search.from || search.to);
}

/** How many filters are set; the time window counts once. */
export function activityFilterCount(search: ActivitySearch): number {
  const keyed = (["actor", "actorKind", "verb", "kind", "target", "via"] as const).filter((key) => search[key] !== undefined).length;
  return keyed + (hasTimeFilter(search) ? 1 : 0);
}

/** The request's filters (ListActivity's optional fields and the scope's time range) for the search. */
export function activityFilters(search: ActivitySearch): ActivityFilters {
  const filters: ActivityFilters = {};
  if (search.actor) filters.actorId = search.actor;
  if (search.actorKind) filters.actorKind = search.actorKind;
  if (search.verb) filters.verb = search.verb;
  if (search.kind) filters.targetKind = search.kind;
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
      return event.verb ? { ...search, verb: event.verb } : search;
    case "target":
      return event.target.kind ? { ...search, kind: event.target.kind, target: event.target.id || undefined } : search;
  }
}

/** A custom range to start from when one is picked: the 24 hours before `now`, to the minute. */
export function defaultCustomRange(now: number): Pick<ActivitySearch, "from" | "to"> {
  const end = Math.ceil(now / 60_000) * 60_000;
  return { from: isoInstant(end - rangeMs("24h")), to: isoInstant(end) };
}

// ── The pickers' values ─────────────────────────────────────────────────────

/** What the feed has shown so far: the actors, verbs and target kinds the pickers offer. */
export interface ActivityFacets {
  /** By id: the name an event gave it. */
  actors: ReadonlyMap<string, string>;
  verbs: ReadonlySet<string>;
  kinds: ReadonlySet<string>;
}

export const NO_FACETS: ActivityFacets = { actors: new Map(), verbs: new Set(), kinds: new Set() };

/**
 * `prev` with what `events` add. The same object when they add nothing, so a
 * page can keep it in state across filters: picking an actor does not take
 * the others out of the picker.
 */
export function mergeFacets(prev: ActivityFacets, events: readonly ActivityEvent[]): ActivityFacets {
  let actors: Map<string, string> | null = null;
  let verbs: Set<string> | null = null;
  let kinds: Set<string> | null = null;
  for (const e of events) {
    if (e.actor.id && !(actors ?? prev.actors).has(e.actor.id)) (actors ??= new Map(prev.actors)).set(e.actor.id, e.actor.name || e.actor.id);
    if (e.verb && !(verbs ?? prev.verbs).has(e.verb)) (verbs ??= new Set(prev.verbs)).add(e.verb);
    if (e.target.kind && !(kinds ?? prev.kinds).has(e.target.kind)) (kinds ??= new Set(prev.kinds)).add(e.target.kind);
  }
  return actors || verbs || kinds ? { actors: actors ?? prev.actors, verbs: verbs ?? prev.verbs, kinds: kinds ?? prev.kinds } : prev;
}

export interface FacetOption {
  value: string;
  label: string;
}

const byLabel = (a: FacetOption, b: FacetOption) => a.label.localeCompare(b.label);

/** A picker's options: the seen values, and the URL's value when the feed has not shown it (a shared link). */
function optionsOf(values: Iterable<string>, selected: string | undefined, label: (value: string) => string): FacetOption[] {
  const set = new Set(values);
  if (selected) set.add(selected);
  return [...set].map((value) => ({ value, label: label(value) })).sort(byLabel);
}

/** An actor-kind option's value in the Actor picker (an actor id never has this prefix's shape: ids are opaque, kinds are three). */
export const ACTOR_KIND_OPTION = (kind: ActorKindParam) => `kind:${kind}`;

const ACTOR_KIND_LABEL: Record<ActorKindParam, string> = { user: "People", machine: "Machines and CI", system: "Reliant" };

/**
 * The Actor picker: every person, every machine, Reliant itself, then each
 * actor seen. Its value is the actor, else the kind.
 */
export function actorMenu(facets: ActivityFacets, search: ActivitySearch): { value: string | undefined; options: FacetOption[] } {
  const kinds = ACTOR_KINDS.map((kind) => ({ value: ACTOR_KIND_OPTION(kind), label: ACTOR_KIND_LABEL[kind] }));
  const actors = optionsOf(facets.actors.keys(), search.actor, (id) => facets.actors.get(id) ?? id);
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

/** Via is a closed set (the server's channels), plus the URL's when it names another. */
export function viaOptions(search: ActivitySearch): FacetOption[] {
  const values: string[] = [...ACTIVITY_VIAS];
  if (search.via && !values.includes(search.via)) values.push(search.via);
  return values.map((value) => ({ value, label: viaLabel(value) }));
}
