// Copyright (c) 2026 Reliant Labs

/**
 * The Overview's week: Monday 00:00 to the next Monday 00:00, local time, by
 * the calendar, so a week with a DST change is 167 or 169 hours, not 168.
 * No imports: the DST test runs it under another time zone in a plain Node.
 */

/** Monday 00:00 of `now`'s week, local time. */
export function startOfWeek(now: Date): Date {
  return new Date(now.getFullYear(), now.getMonth(), now.getDate() - ((now.getDay() + 6) % 7));
}

/** The week `now` is in, [from, to). */
export function weekOf(now: Date): { from: Date; to: Date } {
  const from = startOfWeek(now);
  return { from, to: new Date(from.getFullYear(), from.getMonth(), from.getDate() + 7) };
}
