// Copyright (c) 2025 Reliant Labs

/**
 * Reliant Cloud's platform events as an automation picks them: every event a
 * forge project records (a release promoted, a failed health verdict, an
 * issue, an alert firing) is a trigger type of the `reliant_cloud`
 * integration, generated from control-plane's proto
 * (internal/integrations/catalog/reliant_cloud/events/). There are dozens, so
 * the trigger editor groups them into the families a person thinks in:
 * Releases, Health, Issues & alerts, Security, Tests, and so on.
 *
 * The types themselves are never listed here: they are the catalog's (the
 * generated manifest), so a type control-plane adds appears after a
 * re-vendor with no change here. Only the display grouping is: a family the
 * table below names joins its group, and any other family gets a group of
 * its own, named from the family ("site_audit" → "Site audit").
 *
 * Pure: no React, no RPCs.
 */

import { schemaType, type JsonSchema } from "./jsonSchema";

/** The integration whose triggers are platform events. */
export const PLATFORM_EVENTS_INTEGRATION = "reliant_cloud";

/** One group of the picker, in display order. */
export interface EventFamilyGroup<T> {
  id: string;
  label: string;
  items: T[];
}

// Exact types first (a health verdict is health, not a release), then
// families by prefix. Order is the picker's.
const GROUPS: ReadonlyArray<{ id: string; label: string; types?: readonly string[]; families: readonly string[] }> = [
  { id: "releases", label: "Releases", families: ["release", "promotion", "deploy", "preview", "rollout", "rollback_floor", "bundle", "freeze", "fleet", "policy"] },
  { id: "health", label: "Health", types: ["release.health_verdict"], families: ["gate", "slo", "workload", "heartbeat"] },
  { id: "issues", label: "Issues & alerts", families: ["issue", "alert"] },
  { id: "security", label: "Security", families: ["vulnerability", "sbom"] },
  { id: "tests", label: "Tests", families: ["test_run", "test", "site_audit"] },
  { id: "data", label: "Data", families: ["db"] },
  { id: "domains", label: "Domains", families: ["domain", "cert"] },
  { id: "changes", label: "Changes", families: ["change", "runbook", "spend"] },
];

/** The family of an event type: "release" for "release.promoted". */
export function eventFamily(eventType: string): string {
  const dot = eventType.indexOf(".");
  return dot > 0 ? eventType.slice(0, dot) : eventType;
}

/** The picker group an event type belongs to: a named group, else its own family's. */
export function eventGroupId(eventType: string): string {
  const exact = GROUPS.find((g) => g.types?.includes(eventType));
  if (exact) return exact.id;
  const family = eventFamily(eventType);
  return GROUPS.find((g) => g.families.includes(family))?.id ?? `family:${family}`;
}

/** A family in words: "site_audit" → "Site audit". */
function familyLabel(family: string): string {
  const words = family.replace(/_/g, " ").trim();
  return words ? words[0]!.toUpperCase() + words.slice(1) : "Other";
}

/**
 * Items grouped by the event type each names, in the picker's group order,
 * each group in the order the items came. Empty groups are left out.
 */
export function groupByEventFamily<T>(items: readonly T[], eventTypeOf: (item: T) => string): EventFamilyGroup<T>[] {
  const byGroup = new Map<string, T[]>();
  for (const item of items) {
    const id = eventGroupId(eventTypeOf(item));
    byGroup.set(id, [...(byGroup.get(id) ?? []), item]);
  }
  const out: EventFamilyGroup<T>[] = [];
  for (const g of GROUPS) {
    const groupItems = byGroup.get(g.id);
    if (groupItems?.length) out.push({ id: g.id, label: g.label, items: groupItems });
  }
  // Families no named group claims, each its own group, in the order seen.
  for (const [id, groupItems] of byGroup) {
    if (id.startsWith("family:")) out.push({ id, label: familyLabel(id.slice("family:".length)), items: groupItems });
  }
  return out;
}

/**
 * Whether an IntegrationSource.events entry selects an event type: "*", the
 * exact type, or a trailing ".*" over a prefix (triggers.EventPatternMatches).
 */
export function eventPatternMatches(pattern: string, eventType: string): boolean {
  if (pattern === "*" || pattern === eventType) return true;
  return pattern.endsWith(".*") && eventType.startsWith(pattern.slice(0, -1));
}

/** Whether a trigger's events (exact or wildcard patterns) select eventType. */
export function isEventSelected(selected: readonly string[], eventType: string): boolean {
  return selected.some((pattern) => eventPatternMatches(pattern, eventType));
}

/**
 * The trigger's events with eventTypes turned on or off. Turning a type off
 * that a wildcard selects ("release.*") replaces the wildcard with the other
 * types of `known` it selected, so the rest stay on. Order is kept; a type
 * turned on is appended.
 */
export function setEventsSelected(selected: readonly string[], eventTypes: readonly string[], on: boolean, known: readonly string[]): string[] {
  let next = [...selected];
  for (const eventType of eventTypes) {
    if (on) {
      if (!isEventSelected(next, eventType)) next.push(eventType);
      continue;
    }
    next = next.flatMap((pattern) => {
      if (!eventPatternMatches(pattern, eventType)) return [pattern];
      if (pattern === eventType) return [];
      // A wildcard: keep what else it selected.
      return known.filter((t) => t !== eventType && eventPatternMatches(pattern, t) && !next.includes(t));
    });
  }
  return [...new Set(next)];
}

/**
 * The union of payload schemas, as the server types a filter over a trigger
 * on several events (triggerspec.NewShape): a field any of them declares may
 * be read, and a field they declare with different types is untyped.
 */
export function mergeSchemas(schemas: readonly (JsonSchema | undefined)[]): JsonSchema | undefined {
  let out: JsonSchema | undefined;
  for (const schema of schemas) {
    if (schema) out = out ? mergeTwo(out, schema) : schema;
  }
  return out;
}

function mergeTwo(a: JsonSchema, b: JsonSchema): JsonSchema {
  const ta = schemaType(a);
  const tb = schemaType(b);
  if (ta !== tb) {
    // Different types: the field is there, its type is not known.
    const description = a.description ?? b.description;
    return description ? { description } : {};
  }
  if (ta === "object" && (a.properties || b.properties)) {
    const properties: Record<string, JsonSchema> = { ...(a.properties ?? {}) };
    for (const [name, schema] of Object.entries(b.properties ?? {})) {
      properties[name] = properties[name] ? mergeTwo(properties[name]!, schema) : schema;
    }
    const merged: JsonSchema = { ...a, properties };
    // A field one event lacks is not required of the union.
    merged.required = (a.required ?? []).filter((name) => (b.required ?? []).includes(name));
    return merged;
  }
  if (ta === "array" && a.items && b.items) return { ...a, items: mergeTwo(a.items, b.items) };
  if (a.enum && b.enum) return { ...a, enum: [...new Set([...a.enum, ...b.enum])] };
  return a;
}
