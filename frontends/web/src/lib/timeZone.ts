// Copyright (c) 2026 Reliant Labs

/**
 * Time zones as the app reads them: a person's own (the `timezone` setting)
 * and the word a schedule uses to follow it.
 *
 * A schedule's zone is an IANA name, empty (UTC), or `owner`: the zone of the
 * person whose trigger it is, UTC until one is known (ScheduleSource.timezone
 * in trigger.proto). `owner` is not a zone, and `Intl` throws on it: resolve a
 * schedule's zone here before formatting with it, and name it with the label
 * here before showing it.
 *
 * Throughout, `ownerZone` is the person's setting: a zone, `""` when they have
 * none, and `undefined` when it has not been read.
 */

/** The user-level setting holding a person's IANA time zone. */
export const TIME_ZONE_SETTING_KEY = "timezone";

/** A schedule zone meaning "the time zone of whoever this trigger belongs to". */
export const OWNER_TIMEZONE = "owner";

export function isOwnerTimeZone(zone: string | undefined): boolean {
  return zone?.trim() === OWNER_TIMEZONE;
}

/** The IANA zone a schedule's zone means, for `Intl` and clock arithmetic. */
export function resolveTimeZone(zone: string | undefined, ownerZone?: string): string {
  if (isOwnerTimeZone(zone)) return ownerZone || "UTC";
  return zone?.trim() || "UTC";
}

/** How `timezone: owner` reads to the person it means. */
export function ownerTimeZoneLabel(ownerZone?: string): string {
  if (ownerZone === undefined) return "Your time zone";
  return `Your time zone (${ownerZone || "UTC until set"})`;
}

/** The browser's IANA zone; "" when it does not say. */
export function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}
