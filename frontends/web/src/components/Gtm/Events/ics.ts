// Copyright (c) 2026 Reliant Labs

/**
 * "Add to calendar" for an event, made in the browser (design decision E5,
 * option A): an RFC 5545 `.ics` file every calendar app opens, and a Google
 * Calendar "add event" link. Both are one-way: a later change to the event's
 * dates is not carried to a calendar it was added to.
 *
 * Pure functions: the drawer turns the text into a Blob and downloads it.
 */

import { timestampDate } from "@bufbuild/protobuf/wkt";

import type { GtmEvent } from "@/gen/reliant/v1/gtm_events_pb";

const DAY = /^(\d{4})-(\d{2})-(\d{2})$/;

/** "2026-03-05" as "20260305"; null when it is not a date. */
function compactDay(day: string): string | null {
  const m = DAY.exec(day);
  return m ? `${m[1]}${m[2]}${m[3]}` : null;
}

/** The day after `day` ("YYYY-MM-DD"), compact: an all-day DTEND is exclusive. */
function dayAfter(day: string): string | null {
  const m = DAY.exec(day);
  if (!m) return null;
  const d = new Date(Date.UTC(+m[1]!, +m[2]! - 1, +m[3]! + 1));
  return `${d.getUTCFullYear()}${String(d.getUTCMonth() + 1).padStart(2, "0")}${String(d.getUTCDate()).padStart(2, "0")}`;
}

/** An instant as a UTC DATE-TIME, "20260305T140000Z". */
export function icsUtc(date: Date): string {
  return date.toISOString().replace(/[-:]/g, "").replace(/\.\d{3}/, "");
}

/** RFC 5545 §3.3.11 TEXT: backslash, semicolon, comma and newline escaped. */
export function escapeIcsText(text: string): string {
  return text.replace(/\\/g, "\\\\").replace(/;/g, "\\;").replace(/,/g, "\\,").replace(/\r\n|\r|\n/g, "\\n");
}

const encoder = new TextEncoder();

/**
 * RFC 5545 §3.1 folding: a line over 75 octets continues on the next line,
 * which starts with a space. Counted in UTF-8 bytes, and never inside a
 * character (a code point is never split).
 */
export function foldIcsLine(line: string): string {
  const out: string[] = [];
  let cur = "";
  let bytes = 0;
  // The first line holds 75 octets; a continuation's leading space is one of its 75.
  let limit = 75;
  for (const ch of line) {
    const n = encoder.encode(ch).length;
    if (bytes + n > limit) {
      out.push(cur);
      cur = "";
      bytes = 0;
      limit = 74;
    }
    cur += ch;
    bytes += n;
  }
  out.push(cur);
  return out.join("\r\n ");
}

/** Where the event is: the venue, city and country that are set, or "Online". */
export function eventLocation(event: Pick<GtmEvent, "venue" | "city" | "country" | "online">): string {
  const place = [event.venue, event.city, event.country].map((s) => s.trim()).filter(Boolean).join(", ");
  return place || (event.online ? "Online" : "");
}

/** The calendar entry's description: the links, never the org's notes. */
function description(event: GtmEvent): string {
  const lines = [event.url ? `Event: ${event.url}` : "", event.cfpUrl ? `Call for papers: ${event.cfpUrl}` : "", event.cfpDeadline ? `CFP closes ${event.cfpDeadline}` : ""];
  return [...lines.filter(Boolean), "Added from Reliant GTM."].join("\n");
}

export interface IcsOptions {
  /** DTSTAMP: when the file was made. */
  now: Date;
  prodId?: string;
}

/**
 * The event as a VCALENDAR with one VEVENT. All-day (DTSTART;VALUE=DATE and
 * an exclusive DTEND, the day after ends_on) unless the event has its
 * instants (starts_at and ends_at), which are written in UTC.
 */
export function eventToIcs(event: GtmEvent, { now, prodId = "-//Reliant Labs//Reliant GTM//EN" }: IcsOptions): string {
  const lines = ["BEGIN:VCALENDAR", "VERSION:2.0", `PRODID:${prodId}`, "CALSCALE:GREGORIAN", "METHOD:PUBLISH", "BEGIN:VEVENT", `UID:${event.id}@reliant-gtm`, `DTSTAMP:${icsUtc(now)}`];
  if (event.startsAt && event.endsAt) {
    lines.push(`DTSTART:${icsUtc(timestampDate(event.startsAt))}`, `DTEND:${icsUtc(timestampDate(event.endsAt))}`);
  } else {
    const start = compactDay(event.startsOn);
    const end = dayAfter(event.endsOn || event.startsOn);
    if (start) lines.push(`DTSTART;VALUE=DATE:${start}`);
    if (end) lines.push(`DTEND;VALUE=DATE:${end}`);
  }
  lines.push(`SUMMARY:${escapeIcsText(event.name)}`);
  const location = eventLocation(event);
  if (location) lines.push(`LOCATION:${escapeIcsText(location)}`);
  if (event.url) lines.push(`URL:${event.url}`);
  lines.push(`DESCRIPTION:${escapeIcsText(description(event))}`, "END:VEVENT", "END:VCALENDAR");
  return lines.map(foldIcsLine).join("\r\n") + "\r\n";
}

/** A file name for the event's `.ics`: its name, lowercased and dashed. */
export function icsFileName(event: Pick<GtmEvent, "name">): string {
  const slug = event.name.toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-+|-+$/g, "").slice(0, 60);
  return `${slug || "event"}.ics`;
}

/**
 * A Google Calendar "add event" link, prefilled. The
 * `calendar/render?action=TEMPLATE` format is widely used but Google keeps no
 * current documentation of it, so it may change without notice: the `.ics`
 * file is the dependable path. All-day dates, end exclusive, unless the
 * event has its instants.
 */
export function googleCalendarUrl(event: GtmEvent): string {
  let dates = "";
  if (event.startsAt && event.endsAt) {
    dates = `${icsUtc(timestampDate(event.startsAt))}/${icsUtc(timestampDate(event.endsAt))}`;
  } else {
    const start = compactDay(event.startsOn);
    const end = dayAfter(event.endsOn || event.startsOn);
    if (start && end) dates = `${start}/${end}`;
  }
  const params = new URLSearchParams({ action: "TEMPLATE", text: event.name });
  if (dates) params.set("dates", dates);
  params.set("details", description(event));
  const location = eventLocation(event);
  if (location) params.set("location", location);
  return `https://calendar.google.com/calendar/render?${params.toString()}`;
}
