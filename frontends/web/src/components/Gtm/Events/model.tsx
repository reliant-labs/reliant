// Copyright (c) 2026 Reliant Labs

/**
 * GTM events' labels and the list's grouping: status and placement badges,
 * the days an event runs, and which group (Suggested, Upcoming, Past) a row
 * sits in. Keyed on the generated enums (gen/reliant/v1/gtm_events_pb).
 */

import Badge from "@/components/forge-ui/badge";
import { GtmEventPlacement, GtmEventStatus, type GtmEvent } from "@/gen/reliant/v1/gtm_events_pb";

type BadgeVariant = "success" | "warning" | "error" | "neutral";

export const EVENT_STATUS: Partial<Record<GtmEventStatus, { label: string; variant: BadgeVariant }>> = {
  [GtmEventStatus.SUGGESTED]: { label: "Suggested", variant: "warning" },
  [GtmEventStatus.CONSIDERING]: { label: "Considering", variant: "neutral" },
  [GtmEventStatus.REGISTERED]: { label: "Registered", variant: "success" },
  [GtmEventStatus.ATTENDED]: { label: "Attended", variant: "neutral" },
  [GtmEventStatus.FOLLOWED_UP]: { label: "Followed up", variant: "success" },
  [GtmEventStatus.SKIPPED]: { label: "Skipped", variant: "neutral" },
};

/** Every status, in the lifecycle's order, for a filter. */
export const EVENT_STATUSES: GtmEventStatus[] = [
  GtmEventStatus.SUGGESTED,
  GtmEventStatus.CONSIDERING,
  GtmEventStatus.REGISTERED,
  GtmEventStatus.ATTENDED,
  GtmEventStatus.FOLLOWED_UP,
  GtmEventStatus.SKIPPED,
];

export const eventStatusLabel = (s: GtmEventStatus) => EVENT_STATUS[s]?.label ?? "Unknown";

export function EventStatusBadge({ status }: { status: GtmEventStatus }) {
  const s = EVENT_STATUS[status] ?? { label: "Unknown", variant: "neutral" as const };
  return <Badge label={s.label} variant={s.variant} size="sm" dot />;
}

export const EVENT_PLACEMENT: Partial<Record<GtmEventPlacement, string>> = {
  [GtmEventPlacement.HOME]: "Home",
  [GtmEventPlacement.FLAGSHIP]: "Flagship",
  [GtmEventPlacement.HIGH_VALUE]: "High-value",
  [GtmEventPlacement.ONLINE]: "Online",
};

/** The placements a filter offers (UNKNOWN is "not placed": no badge). */
export const EVENT_PLACEMENTS: GtmEventPlacement[] = [GtmEventPlacement.HOME, GtmEventPlacement.FLAGSHIP, GtmEventPlacement.HIGH_VALUE, GtmEventPlacement.ONLINE];

/** Where an event sits against the org's location rule; neutral, since it is not a status. None when unplaced. */
export function PlacementBadge({ placement }: { placement: GtmEventPlacement }) {
  const label = EVENT_PLACEMENT[placement];
  return label ? <Badge label={label} variant="neutral" size="sm" /> : null;
}

/** Today in the browser's zone, "YYYY-MM-DD": what an event's own days compare with. */
export function localDay(d: Date = new Date()): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
}

/** A "YYYY-MM-DD" day as a local Date (midnight); null when it is not one. */
export function parseDay(day: string): Date | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day);
  return m ? new Date(+m[1]!, +m[2]! - 1, +m[3]!) : null;
}

/** Whole days from `today` to `day` (negative: past); null when `day` is not a date. */
export function daysUntil(day: string, today: string): number | null {
  const a = parseDay(today);
  const b = parseDay(day);
  if (!a || !b) return null;
  return Math.round((b.getTime() - a.getTime()) / 86_400_000);
}

const dayFmt = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric", year: "numeric" });
const dayNoYearFmt = new Intl.DateTimeFormat(undefined, { month: "short", day: "numeric" });

/** "Mar 5, 2026", or "Mar 5 – 7, 2026" style for a multi-day event. */
export function eventDays(event: Pick<GtmEvent, "startsOn" | "endsOn">): string {
  const start = parseDay(event.startsOn);
  const end = parseDay(event.endsOn || event.startsOn);
  if (!start) return event.startsOn || "No date";
  if (!end || end.getTime() === start.getTime()) return dayFmt.format(start);
  return `${start.getFullYear() === end.getFullYear() ? dayNoYearFmt.format(start) : dayFmt.format(start)} – ${dayFmt.format(end)}`;
}

/** A "YYYY-MM-DD" day as "Mar 5, 2026". */
export function formatEventDay(day: string): string {
  const d = parseDay(day);
  return d ? dayFmt.format(d) : day;
}

/** Where: the city (and country), or Online. */
export function eventPlace(event: Pick<GtmEvent, "city" | "country" | "online">): string {
  const place = [event.city, event.country].filter((s) => s.trim()).join(", ");
  if (place) return event.online ? `${place} · Online` : place;
  return event.online ? "Online" : "Place not known";
}

/** "Fit 0.8", or null when fit was not judged. */
export function fitLabel(fit: number | undefined): string | null {
  return fit === undefined ? null : `Fit ${(Math.round(fit * 10) / 10).toFixed(1)}`;
}

/** "CFP closes Mar 5, 2026 · closes in 6 days", the second part only within 14 days and not past. */
export function cfpLabel(deadline: string, today: string): string | null {
  if (!deadline) return null;
  const n = daysUntil(deadline, today);
  const base = `CFP closes ${formatEventDay(deadline)}`;
  if (n === null || n < 0 || n > 14) return n !== null && n < 0 ? `CFP closed ${formatEventDay(deadline)}` : base;
  return `${base} · ${n === 0 ? "closes today" : `closes in ${n} ${n === 1 ? "day" : "days"}`}`;
}

export type EventGroup = "suggested" | "upcoming" | "past" | "skipped";

/**
 * Which group a row sits in: SUGGESTED is Suggested; ATTENDED and FOLLOWED_UP
 * are Past, as is anything that has ended; SKIPPED is its own (hidden behind
 * the filter); the rest, CONSIDERING and REGISTERED that have not ended, are
 * Upcoming.
 */
export function eventGroup(event: Pick<GtmEvent, "status" | "startsOn" | "endsOn">, today: string): EventGroup {
  if (event.status === GtmEventStatus.SKIPPED) return "skipped";
  if (event.status === GtmEventStatus.SUGGESTED) return "suggested";
  if (event.status === GtmEventStatus.ATTENDED || event.status === GtmEventStatus.FOLLOWED_UP) return "past";
  const last = event.endsOn || event.startsOn;
  return last && last < today ? "past" : "upcoming";
}

/**
 * The statuses a person may mark next, as the buttons offer them: every
 * marker but the one it has. GTM never registers or pays: each is what a
 * person did.
 */
export const STATUS_ACTIONS: { status: GtmEventStatus; label: string }[] = [
  { status: GtmEventStatus.CONSIDERING, label: "Consider" },
  { status: GtmEventStatus.REGISTERED, label: "Registered" },
  { status: GtmEventStatus.ATTENDED, label: "Attended" },
  { status: GtmEventStatus.FOLLOWED_UP, label: "Followed up" },
  { status: GtmEventStatus.SKIPPED, label: "Skip" },
];
