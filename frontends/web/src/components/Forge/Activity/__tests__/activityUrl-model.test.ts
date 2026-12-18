// Copyright (c) 2026 Reliant Labs

/**
 * The Activity page's URL model: what a link's filters mean, what they send
 * to ListActivity, how a row's click adds one, and that the console's own
 * keys (env, projects, only, range) survive every change.
 */

import { describe, expect, it } from "vitest";

import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

import {
  activityFilterCount,
  activityFilters,
  actorMenu,
  defaultCustomRange,
  filterByEvent,
  kindOptions,
  mergeFacets,
  NO_FACETS,
  pickActivitySearch,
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
    expect(pickActivitySearch({ actor: "u-maya", actorKind: "user", verb: "promote", kind: "release", target: "v1.8.4", via: "cli", period: "7d" })).toEqual({
      actor: "u-maya",
      actorKind: "user",
      verb: "promote",
      kind: "release",
      target: "v1.8.4",
      via: "cli",
      period: "7d",
    });
  });

  it("reads an id the router parsed as a number as its text", () => {
    expect(pickActivitySearch({ actor: 1234, target: 42 })).toEqual({ actor: "1234", target: "42" });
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
    const prev = { env: "prod", projects: "shop,billing", only: "shop", range: "1h", verb: "rotate", period: "7d" };
    expect(withActivitySearch(prev, { actor: "u-maya" })).toEqual({ env: "prod", projects: "shop,billing", only: "shop", range: "1h", actor: "u-maya" });
    expect(withActivitySearch(prev, {})).toEqual({ env: "prod", projects: "shop,billing", only: "shop", range: "1h" });
  });

  it("round-trips through pickActivitySearch", () => {
    const search = { actor: "u-maya", kind: "release", target: "v1.8.4", from: "2026-11-17T09:00:00Z", to: "2026-11-18T09:00:00Z" };
    expect(pickActivitySearch(withActivitySearch({ env: "all" }, search))).toEqual(search);
  });
});

describe("activityFilters", () => {
  it("maps each key onto ListActivity's field", () => {
    expect(activityFilters({ actor: "u-maya", actorKind: "user", verb: "promote", kind: "release", target: "v1.8.4", via: "cli" })).toEqual({
      actorId: "u-maya",
      actorKind: "user",
      verb: "promote",
      targetKind: "release",
      targetId: "v1.8.4",
      via: "cli",
    });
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
    expect(activityFilterCount({ verb: "promote", from: "2026-11-17T09:00:00Z", to: "2026-11-18T09:00:00Z" })).toBe(2);
    expect(activityFilterCount({ kind: "release", target: "v1", period: "7d" })).toBe(3);
  });
});

describe("filterByEvent (click to filter)", () => {
  it("adds the row's actor, replacing an actor kind", () => {
    expect(filterByEvent({ actorKind: "machine", verb: "cut" }, "actor", event())).toEqual({ actor: "u-maya", actorKind: undefined, verb: "cut" });
  });

  it("filters by kind when the actor has no id", () => {
    expect(filterByEvent({}, "actor", event({ actor: { id: "", name: "reliant", kind: "system" } }))).toEqual({ actor: undefined, actorKind: "system" });
    expect(filterByEvent({ via: "cli" }, "actor", event({ actor: { id: "", name: "", kind: "unknown" } }))).toEqual({ via: "cli" });
  });

  it("adds the row's verb", () => {
    expect(filterByEvent({ period: "7d" }, "verb", event({ verb: "rotate" }))).toEqual({ period: "7d", verb: "rotate" });
  });

  it("adds the row's object: its kind and its id", () => {
    expect(filterByEvent({}, "target", event())).toEqual({ kind: "release", target: "v1.8.4" });
    expect(filterByEvent({ target: "old" }, "target", event({ target: { kind: "token", id: "", label: "" } }))).toEqual({ kind: "token", target: undefined });
  });
});

describe("the pickers", () => {
  const facets = mergeFacets(NO_FACETS, [
    event(),
    event({ id: "a2", actor: { id: "token-ci", name: "ci", kind: "machine" }, verb: "cut" }),
    event({ id: "a3", verb: "query_database", target: { kind: "database", id: "shop", label: "shop" } }),
  ]);

  it("merges what the feed shows, and is the same object when nothing is new", () => {
    expect([...facets.actors]).toEqual([
      ["u-maya", "maya"],
      ["token-ci", "ci"],
    ]);
    expect([...facets.verbs]).toEqual(["promote", "cut", "query_database"]);
    expect([...facets.kinds]).toEqual(["release", "database"]);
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
    expect(kindOptions(facets, { kind: "alert_receiver" }).map((o) => o.label)).toEqual(["Alert receiver", "Database", "Release"]);
  });

  it("offers every channel", () => {
    expect(viaOptions({}).map((o) => o.label)).toEqual(["Console", "CLI", "CI", "API", "Reliant"]);
    expect(viaOptions({ via: "webhook" }).at(-1)).toEqual({ value: "webhook", label: "Webhook" });
  });
});

it("starts a custom range at the 24 hours before now, to the minute", () => {
  expect(defaultCustomRange(T + 20_000)).toEqual({ from: "2026-11-17T15:31:00Z", to: "2026-11-18T15:31:00Z" });
});
