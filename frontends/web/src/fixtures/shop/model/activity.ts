// Copyright (c) 2025 Reliant Labs

/**
 * shop's activity feed, once, for both of its readers: the observability
 * views' ObservabilityApi (issues.ts) and the wire's ActivityService
 * (handlers/console.ts). Every actor is the cast, CI or the platform itself.
 */

import { ACTIVITY_FACET_CAP, type ActivityEvent, type ActivityFacetCounts, type ActivityFilters, type ActivityValueCount } from "@/services/controlPlane/observability/activityApi";

import { DEMO_PROJECT } from "../handlers/scope";
import { DAY, DEMO_CI_ACTOR, DEMO_INCIDENT, demoPerson, HOUR, MINUTE, RUNNING } from "../shopStory";

const ENV = { dev: { id: "env-dev", name: "dev" }, staging: { id: "env-staging", name: "staging" }, prod: { id: "env-prod", name: "prod" } };

const user = (handle: string): ActivityEvent["actor"] => ({ id: demoPerson(handle)?.id ?? `user-${handle}`, name: handle, kind: "user" });
const CI: ActivityEvent["actor"] = { id: "token-ci", name: DEMO_CI_ACTOR, kind: "machine" };
const PLATFORM: ActivityEvent["actor"] = { id: "reliant", name: "reliant", kind: "system" };
/** The machine and platform actors: the org's, like its people, so the same in every app's feed. */
export const ORG_ACTOR_IDS: readonly string[] = [CI.id, PLATFORM.id];

const ISSUE = { kind: "issue", id: DEMO_INCIDENT.issueId, label: DEMO_INCIDENT.error };

/** Newest first. */
export function shopActivity(now: number, app: string = DEMO_PROJECT): ActivityEvent[] {
  const at = (ago: number) => now - ago;
  const events: Omit<ActivityEvent, "project">[] = [
    { id: "act-promote-dev-v184", atMs: at(RUNNING["env-dev"].age), actor: user("maya"), verb: "promote", target: { kind: "release", id: "v1.8.4", label: "v1.8.4" }, env: ENV.dev, via: "cli", detail: { from: "v1.8.3" } },
    {
      id: "act-query-prod",
      atMs: at(18 * MINUTE),
      actor: user("maya"),
      verb: "query_database",
      target: { kind: "database", id: "shop", label: "shop" },
      env: ENV.prod,
      via: "console",
      detail: { reason: "orders left in payment_failed since v1.8.3", row_count: "41", duration_ms: "27", sql_sha256: "3f9a1c2b7d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8" },
    },
    { id: "act-cut-v184", atMs: at(30 * MINUTE), actor: CI, verb: "cut", target: { kind: "release", id: "v1.8.4", label: "v1.8.4" }, env: ENV.dev, via: "ci", detail: {} },
    { id: "act-assign-incident", atMs: at(35 * MINUTE), actor: user("jon"), verb: "assign", target: ISSUE, env: ENV.prod, via: "console", detail: { assignee: "maya" } },
    { id: "act-opened-incident", atMs: at(38 * MINUTE), actor: PLATFORM, verb: "issue_opened", target: ISSUE, env: ENV.prod, via: "reliant", detail: { platform: "server", service: "api", status: "new", version: DEMO_INCIDENT.release } },
    { id: "act-promote-prod-v183", atMs: at(RUNNING["env-prod"].age), actor: user("jon"), verb: "promote", target: { kind: "release", id: "v1.8.3", label: "v1.8.3" }, env: ENV.prod, via: "cli", detail: { from: "v1.8.2" } },
    { id: "act-promote-staging-v183", atMs: at(RUNNING["env-staging"].age), actor: user("jon"), verb: "promote", target: { kind: "release", id: "v1.8.3", label: "v1.8.3" }, env: ENV.staging, via: "cli", detail: { from: "v1.8.2" } },
    { id: "act-cut-v183", atMs: at(26 * HOUR), actor: CI, verb: "cut", target: { kind: "release", id: "v1.8.3", label: "v1.8.3" }, env: ENV.dev, via: "ci", detail: {} },
    { id: "act-rotate-session", atMs: at(3 * DAY), actor: user("priya"), verb: "rotate", target: { kind: "secret", id: "SESSION_SIGNING_KEY", label: "SESSION_SIGNING_KEY" }, env: ENV.prod, via: "cli", detail: {} },
    { id: "act-rotate-webhook", atMs: at(4.6 * DAY), actor: user("priya"), verb: "rotate", target: { kind: "secret", id: "PAYMENTS_WEBHOOK_SECRET", label: "PAYMENTS_WEBHOOK_SECRET" }, env: ENV.staging, via: "cli", detail: {} },
    {
      id: "act-resolve-lock",
      atMs: at(5 * DAY - 2 * HOUR),
      actor: user("priya"),
      verb: "resolve",
      target: { kind: "issue", id: "iss-inventory-lock", label: 'Reserve: could not obtain lock on row in relation "stock"' },
      env: ENV.prod,
      via: "console",
      detail: { platform: "server", service: "inventory", status: "resolved", from: "unresolved", resolve_in: "version", version: "v1.8.2" },
    },
  ];
  return events.map((e) => ({ ...e, project: app })).sort((a, b) => b.atMs - a.atMs);
}

/**
 * Whether an event holds a search's free text, as control-plane matches it
 * (forge pkg/activity): a case-insensitive literal substring (% and _ are
 * themselves) of the actor's id and name, the verb, the target's kind, id and
 * label, the via, the procedure (the model has none) and detail's values.
 * Surrounding space is ignored; blank matches everything.
 */
export function activityHasText(e: ActivityEvent, query: string | undefined): boolean {
  const q = query?.trim().toLowerCase();
  if (!q) return true;
  const fields = [e.actor.id, e.actor.name, e.verb, e.target.kind, e.target.id, e.target.label, e.via, ...Object.values(e.detail)];
  return fields.some((field) => field.toLowerCase().includes(q));
}

/**
 * Whether an event is one ListActivity's filters keep, as control-plane
 * matches them: each exact but the free text, a list matching any of its
 * values, AND-combined, the window half-open [start, end) with a relative
 * one resolved against the pack's `now`.
 */
export function activityMatches(e: ActivityEvent, req: ActivityFilters & { envIds?: readonly string[] }, now: number): boolean {
  if (req.envIds?.length && !(e.env && req.envIds.includes(e.env.id))) return false;
  if (!activityHasText(e, req.query)) return false;
  if (req.actorId && e.actor.id !== req.actorId) return false;
  if (req.actorKind && e.actor.kind !== req.actorKind) return false;
  if (req.verb && e.verb !== req.verb) return false;
  if (req.verbs?.length && !req.verbs.includes(e.verb)) return false;
  if (req.targetKind && e.target.kind !== req.targetKind) return false;
  if (req.targetKinds?.length && !req.targetKinds.includes(e.target.kind)) return false;
  if (req.targetId && e.target.id !== req.targetId) return false;
  if (req.via && e.via !== req.via) return false;
  const w = req.window;
  if (w) {
    const [start, end] = "lastMs" in w ? [now - (w.endsAgoMs ?? 0) - w.lastMs, now - (w.endsAgoMs ?? 0)] : [w.startMs, w.endMs];
    if (start !== undefined && e.atMs < start) return false;
    if (end !== undefined && e.atMs >= end) return false;
  }
  return true;
}

/**
 * ListActivityFacets over the events a request selects, as control-plane
 * counts them: each value with its events, most first, ties by value, each
 * list cut at ACTIVITY_FACET_CAP; an event with no via is not counted there.
 */
export function activityFacetCounts(events: readonly ActivityEvent[]): ActivityFacetCounts {
  const tally = (values: readonly string[]): ActivityValueCount[] => {
    const counts = new Map<string, number>();
    for (const v of values) if (v) counts.set(v, (counts.get(v) ?? 0) + 1);
    return [...counts].map(([value, count]) => ({ value, count })).sort((a, b) => b.count - a.count || a.value.localeCompare(b.value));
  };
  const actors = new Map<string, ActivityFacetCounts["actors"][number]>();
  for (const e of events) {
    const seen = actors.get(e.actor.id);
    actors.set(e.actor.id, { id: e.actor.id, name: e.actor.name, kind: e.actor.kind, count: (seen?.count ?? 0) + 1 });
  }
  const all = {
    actors: [...actors.values()].sort((a, b) => b.count - a.count || a.id.localeCompare(b.id)),
    verbs: tally(events.map((e) => e.verb)),
    targetKinds: tally(events.map((e) => e.target.kind)),
    vias: tally(events.map((e) => e.via)),
  };
  const truncated = Object.values(all).some((list) => list.length > ACTIVITY_FACET_CAP);
  return {
    actors: all.actors.slice(0, ACTIVITY_FACET_CAP),
    verbs: all.verbs.slice(0, ACTIVITY_FACET_CAP),
    targetKinds: all.targetKinds.slice(0, ACTIVITY_FACET_CAP),
    vias: all.vias.slice(0, ACTIVITY_FACET_CAP),
    truncated,
  };
}
