// Copyright (c) 2026 Reliant Labs

/**
 * The Activity page's URL model: what a link's search and filters mean, what
 * they send to ListActivity, how a row's click adds one, that the console's
 * own keys (env, projects, only, range) survive every change, what an older
 * control plane is sent, and what the pickers offer from the server's facets
 * or, without them, the loaded rows.
 */

import { describe, expect, it } from "vitest";

import type { ActivityEvent, ActivityFacetCounts } from "@/services/controlPlane/observability/activityApi";

import {
  activityFilterCount,
  activityFilters,
  activityQueryError,
  actorMenu,
  defaultCustomRange,
  facetSearch,
  filterByEvent,
  kindOptions,
  mergeFacets,
  NO_FACETS,
  pickActivitySearch,
  serverFacets,
  supportedSearch,
  verbOptions,
  viaOptions,
  withActivitySearch,
  withActor,
} from "../activityUrl-model";

const T = Date.UTC(2026, 10, 18, 15, 30);

function event(over: Partial<ActivityEvent> = {}): ActivityEvent {
  return {
    id: "a1",
    atMs: T,
    actor: { id: "u-maya", name: "maya", kind: "user" },
    verb: "promote",
    target: { kind: "release", id: "v1.8.4", label: "v1.8.4" },
    env: { id: "env-prod", name: "prod" },
    project: "shop",
    via: "cli",
    detail: {},
    ...over,
  };
}

describe("pickActivitySearch", () => {
  it("keeps every filter key a link names", () => {
    expect(pickActivitySearch({ q: " refund ", actor: "u-maya", actorKind: "user", verb: "promote", kind: "release", target: "v1.8.4", via: "cli", period: "7d" })).toEqual({
      q: "refund",
      actor: "u-maya",
      actorKind: "user",
      verb: ["promote"],
      kind: ["release"],
      target: "v1.8.4",
      via: "cli",
      period: "7d",
    });
  });

  it("reads an id the router parsed as a number as its text", () => {
    expect(pickActivitySearch({ actor: 1234, target: 42, q: 404 })).toEqual({ actor: "1234", target: "42", q: "404" });
  });

  it("reads several actions and object types as lists, a bare value as a list of one, dropping repeats and what does not fit", () => {
    expect(pickActivitySearch({ verb: ["promote", "rollback", "promote", "", "x".repeat(65)], kind: "release" })).toEqual({ verb: ["promote", "rollback"], kind: ["release"] });
    expect(pickActivitySearch({ verb: Array.from({ length: 25 }, (_, i) => `v${i}`) }).verb).toHaveLength(20);
    expect(pickActivitySearch({ verb: [], kind: [{}] })).toEqual({});
  });

  it("keeps a search longer than the server takes, so the page can say so rather than drop it", () => {
    expect(pickActivitySearch({ q: "x".repeat(250) }).q).toHaveLength(250);
  });

  it("drops what does not fit: an unknown kind or period, empty text, a value past the server's max length", () => {
    expect(pickActivitySearch({ actorKind: "robot", period: "90d", verb: "  ", kind: "x".repeat(65), via: true, actor: {} })).toEqual({});
  });

  it("is a custom range with from and to, normalized to the second in UTC", () => {
    expect(pickActivitySearch({ from: "2026-11-17T09:00:00.000Z", to: "2026-11-18T09:00:00+00:00" })).toEqual({ from: "2026-11-17T09:00:00Z", to: "2026-11-18T09:00:00Z" });
    expect(pickActivitySearch({ from: "2026-11-17T09:00:00Z" })).toEqual({ from: "2026-11-17T09:00:00Z" });
  });

  it("drops an inverted or empty range, and a range beside a period (the period wins)", () => {
    expect(pickActivitySearch({ from: "2026-11-18T09:00:00Z", to: "2026-11-17T09:00:00Z" })).toEqual({});
    expect(pickActivitySearch({ from: "2026-11-18T09:00:00Z", to: "2026-11-18T09:00:00Z" })).toEqual({});
    expect(pickActivitySearch({ from: "not a date" })).toEqual({});
    expect(pickActivitySearch({ period: "24h", from: "2026-11-17T09:00:00Z" })).toEqual({ period: "24h" });
  });
});

describe("withActivitySearch", () => {
  it("replaces the page's filters and keeps the console's keys", () => {
    const prev = { env: "prod", projects: "shop,billing", only: "shop", range: "1h", verb: "rotate", period: "7d", q: "old" };
    expect(withActivitySearch(prev, { actor: "u-maya" })).toEqual({ env: "prod", projects: "shop,billing", only: "shop", range: "1h", actor: "u-maya" });
    expect(withActivitySearch(prev, {})).toEqual({ env: "prod", projects: "shop,billing", only: "shop", range: "1h" });
  });

  it("writes a list of one bare (as links from before multi-select), several as a list, and none not at all", () => {
    expect(withActivitySearch({}, { verb: ["promote"], kind: ["release", "token"] })).toEqual({ verb: "promote", kind: ["release", "token"] });
    expect(withActivitySearch({ verb: "promote" }, { verb: [] })).toEqual({});
  });

  it("round-trips through pickActivitySearch", () => {
    const search = { q: "refund", actor: "u-maya", verb: ["promote", "rollback"], kind: ["release"], target: "v1.8.4", from: "2026-11-17T09:00:00Z", to: "2026-11-18T09:00:00Z" };
    expect(pickActivitySearch(withActivitySearch({ env: "all" }, search))).toEqual(search);
  });
});

describe("activityFilters", () => {
  it("maps each key onto ListActivity's field, a list of one in its single-value field too (which every control plane applies)", () => {
    expect(activityFilters({ q: "refund", actor: "u-maya", actorKind: "user", verb: ["promote"], kind: ["release"], target: "v1.8.4", via: "cli" })).toEqual({
      query: "refund",
      actorId: "u-maya",
      actorKind: "user",
      verb: "promote",
      verbs: ["promote"],
      targetKind: "release",
      targetKinds: ["release"],
      targetId: "v1.8.4",
      via: "cli",
    });
  });

  it("sends several actions and object types as lists only", () => {
    expect(activityFilters({ verb: ["promote", "rollback"], kind: ["release", "token"] })).toEqual({ verbs: ["promote", "rollback"], targetKinds: ["release", "token"] });
  });

  it("sends a period as a relative window, so a shared link is the period before it is opened", () => {
    expect(activityFilters({ period: "1h" }).window).toEqual({ lastMs: 3_600_000 });
    expect(activityFilters({ period: "30d" }).window).toEqual({ lastMs: 30 * 86_400_000 });
  });

  it("sends a custom range as absolute bounds, either open", () => {
    expect(activityFilters({ from: "2026-11-17T09:00:00Z", to: "2026-11-18T09:00:00Z" }).window).toEqual({
      startMs: Date.UTC(2026, 10, 17, 9),
      endMs: Date.UTC(2026, 10, 18, 9),
    });
    expect(activityFilters({ to: "2026-11-18T09:00:00Z" }).window).toEqual({ endMs: Date.UTC(2026, 10, 18, 9) });
  });

  it("sends nothing unfiltered: all time, everyone", () => {
    expect(activityFilters({})).toEqual({});
  });
});

describe("activityFilterCount", () => {
  it("counts the time window once", () => {
    expect(activityFilterCount({})).toBe(0);
    expect(activityFilterCount({ verb: ["promote"], from: "2026-11-17T09:00:00Z", to: "2026-11-18T09:00:00Z" })).toBe(2);
    expect(activityFilterCount({ q: "refund", kind: ["release", "token"], target: "v1", period: "7d" })).toBe(4);
  });
});

describe("activityQueryError", () => {
  it("refuses a search past the server's 200 characters, counting code points as it does, and nothing else", () => {
    expect(activityQueryError(undefined)).toBeNull();
    expect(activityQueryError("x".repeat(200))).toBeNull();
    expect(activityQueryError(`  ${"x".repeat(200)}  `)).toBeNull();
    expect(activityQueryError("🔑".repeat(200))).toBeNull();
    expect(activityQueryError("x".repeat(201))).toBe("A search can be at most 200 characters; this one is 201. Shorten it to search.");
  });
});

describe("supportedSearch (a control plane from before search)", () => {
  it("drops the free text and any list of several, and says so", () => {
    expect(supportedSearch({ q: "refund", verb: ["promote", "rollback"], kind: ["release", "token"], target: "v1", via: "cli" })).toEqual({
      search: { via: "cli" },
      dropped: ["search", "several actions", "several object types"],
    });
  });

  it("keeps a list of one: it is also sent in the field every control plane reads", () => {
    expect(supportedSearch({ verb: ["promote"], kind: ["release"], target: "v1" })).toEqual({ search: { verb: ["promote"], kind: ["release"], target: "v1" }, dropped: [] });
  });
});

describe("facetSearch", () => {
  const search = { q: "refund", actor: "u-maya", verb: ["promote"], kind: ["release"], target: "v1", via: "cli", period: "7d" as const };
  it("counts each picker over every filter but its own", () => {
    expect(facetSearch(search, "actor")).toMatchObject({ q: "refund", actor: undefined, actorKind: undefined, verb: ["promote"], via: "cli" });
    expect(facetSearch(search, "verb")).toMatchObject({ actor: "u-maya", verb: undefined, kind: ["release"] });
    // An object is of its kind: the kind's picker drops it too.
    expect(facetSearch(search, "kind")).toMatchObject({ kind: undefined, target: undefined, verb: ["promote"] });
    expect(facetSearch(search, "via")).toMatchObject({ via: undefined, period: "7d" });
  });
});

describe("filterByEvent (click to filter)", () => {
  it("adds the row's actor, replacing an actor kind", () => {
    expect(filterByEvent({ actorKind: "machine", verb: ["cut"] }, "actor", event())).toEqual({ actor: "u-maya", actorKind: undefined, verb: ["cut"] });
  });

  it("filters by kind when the actor has no id", () => {
    expect(filterByEvent({}, "actor", event({ actor: { id: "", name: "reliant", kind: "system" } }))).toEqual({ actor: undefined, actorKind: "system" });
    expect(filterByEvent({ via: "cli" }, "actor", event({ actor: { id: "", name: "", kind: "unknown" } }))).toEqual({ via: "cli" });
  });

  it("adds the row's verb", () => {
    expect(filterByEvent({ period: "7d", verb: ["cut", "promote"] }, "verb", event({ verb: "rotate" }))).toEqual({ period: "7d", verb: ["rotate"] });
  });

  it("adds the row's object: its kind and its id", () => {
    expect(filterByEvent({}, "target", event())).toEqual({ kind: ["release"], target: "v1.8.4" });
    expect(filterByEvent({ target: "old" }, "target", event({ target: { kind: "token", id: "", label: "" } }))).toEqual({ kind: ["token"], target: undefined });
  });
});

describe("the pickers, from the loaded rows (no facets)", () => {
  const facets = mergeFacets(NO_FACETS, [
    event(),
    event({ id: "a2", actor: { id: "token-ci", name: "ci", kind: "machine" }, verb: "cut" }),
    event({ id: "a3", verb: "query_database", target: { kind: "database", id: "shop", label: "shop" } }),
  ]);

  it("merges what the feed shows, and is the same object when nothing is new", () => {
    expect([...facets.actors]).toEqual([
      ["u-maya", { name: "maya", kind: "user" }],
      ["token-ci", { name: "ci", kind: "machine" }],
    ]);
    expect([...facets.verbs.keys()]).toEqual(["promote", "cut", "query_database"]);
    expect([...facets.kinds.keys()]).toEqual(["release", "database"]);
    expect(mergeFacets(facets, [event()])).toBe(facets);
  });

  it("offers the actor kinds, then each actor; its value is the actor, else the kind", () => {
    const menu = actorMenu(facets, { actorKind: "machine" });
    expect(menu.value).toBe("kind:machine");
    expect(menu.options.map((o) => o.label)).toEqual(["People", "Machines and CI", "Reliant", "ci", "maya"]);
    expect(actorMenu(facets, { actor: "u-gone" }).options.at(-1)).toEqual({ value: "u-gone", label: "u-gone" });
    expect(withActor({ actor: "u-maya" }, "kind:user")).toEqual({ actor: undefined, actorKind: "user" });
    expect(withActor({ actorKind: "user" }, "token-ci")).toEqual({ actor: "token-ci", actorKind: undefined });
    expect(withActor({ actor: "token-ci" }, undefined)).toEqual({ actor: undefined, actorKind: undefined });
  });

  it("phrases verbs and kinds, and keeps a linked value the feed has not shown", () => {
    expect(verbOptions(facets, {}).map((o) => o.label)).toEqual(["Cut", "Promoted", "Queried a database"]);
    expect(kindOptions(facets, { kind: ["alert_receiver"] }).map((o) => o.label)).toEqual(["Alert receiver", "Database", "Release"]);
  });

  it("offers every channel", () => {
    expect(viaOptions(facets, {}).map((o) => o.label)).toEqual(["Console", "CLI", "CI", "API", "Reliant"]);
    expect(viaOptions(facets, { via: "webhook" }).at(-1)).toEqual({ value: "webhook", label: "Webhook" });
  });
});

describe("the pickers, from ListActivityFacets", () => {
  const answer = (over: Partial<ActivityFacetCounts> = {}): ActivityFacetCounts => ({
    actors: [
      { id: "u-maya", name: "maya", kind: "user", count: 7 },
      { id: "token-ci", name: "ci", kind: "machine", count: 3 },
      { id: "u-jon", name: "jon", kind: "user", count: 1 },
    ],
    verbs: [
      { value: "promote", count: 6 },
      { value: "cut", count: 4 },
    ],
    targetKinds: [{ value: "release", count: 10 }],
    vias: [{ value: "cli", count: 9 }],
    truncated: false,
    ...over,
  });
  const one = (a: ActivityFacetCounts) => serverFacets({ actor: [a], verb: [a], kind: [a], via: [a] });

  it("offers what the server counted, most first, with each count; a kind is its actors' sum", () => {
    const facets = one(answer());
    expect(verbOptions(facets, {})).toEqual([
      { value: "promote", label: "Promoted", count: 6 },
      { value: "cut", label: "Cut", count: 4 },
    ]);
    expect(actorMenu(facets, {}).options.map((o) => [o.label, o.count])).toEqual([
      ["People", 8],
      ["Machines and CI", 3],
      ["Reliant", 0],
      ["maya", 7],
      ["ci", 3],
      ["jon", 1],
    ]);
    // Only the channels with events, counted; a linked one the facets lack stays, uncounted.
    expect(viaOptions(facets, { via: "api" })).toEqual([
      { value: "cli", label: "CLI", count: 9 },
      { value: "api", label: "API" },
    ]);
    expect(facets.truncated.size).toBe(0);
  });

  it("marks only the pickers the server cut at 100, and then does not sum a kind", () => {
    const actors = Array.from({ length: 100 }, (_, i) => ({ id: `u${i}`, name: `u${i}`, kind: "user" as const, count: 1 }));
    const facets = one(answer({ actors, truncated: true }));
    expect([...facets.truncated]).toEqual(["actor"]);
    expect(actorMenu(facets, {}).options[0]).toEqual({ value: "kind:user", label: "People" });
  });

  it("merges several apps' answers by value, uncounted: each counts the org-wide events again", () => {
    const shop = answer();
    const blog = answer({ verbs: [{ value: "rotate", count: 2 }] });
    const facets = serverFacets({ actor: [shop, blog], verb: [shop, blog], kind: [shop, blog], via: [shop, blog] }, false);
    expect(verbOptions(facets, {})).toEqual([
      { value: "cut", label: "Cut" },
      { value: "promote", label: "Promoted" },
      { value: "rotate", label: "Rotated" },
    ]);
    expect(actorMenu(facets, {}).options[0]).toEqual({ value: "kind:user", label: "People" });
  });
});

it("starts a custom range at the 24 hours before now, to the minute", () => {
  expect(defaultCustomRange(T + 20_000)).toEqual({ from: "2026-11-17T15:31:00Z", to: "2026-11-18T15:31:00Z" });
});
