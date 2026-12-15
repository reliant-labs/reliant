// Copyright (c) 2026 Reliant Labs

/** The `.ics` builder (RFC 5545: TEXT escaping, CRLF, 75-octet folding) and the Google Calendar link. */

import { create } from "@bufbuild/protobuf";
import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { describe, expect, it } from "vitest";

import { GtmEventSchema } from "@/gen/reliant/v1/gtm_events_pb";

import { escapeIcsText, eventToIcs, foldIcsLine, googleCalendarUrl, icsFileName } from "../ics";

const NOW = new Date(Date.UTC(2026, 11, 9, 15, 30, 0));
const kcd = create(GtmEventSchema, {
  id: "ev-1",
  name: "KCD Florida",
  startsOn: "2026-03-05",
  endsOn: "2026-03-06",
  venue: "Miami Dade College",
  city: "Miami",
  country: "US",
  url: "https://kcd.example/florida",
  cfpUrl: "https://kcd.example/cfp",
  cfpDeadline: "2026-01-15",
  notesMd: "private: our booth budget",
});

const unfold = (ics: string) => ics.replace(/\r\n /g, "");

describe("escapeIcsText", () => {
  it("escapes backslash, semicolon, comma and newlines", () => {
    expect(escapeIcsText("a\\b;c,d\ne\r\nf")).toBe("a\\\\b\\;c\\,d\\ne\\nf");
  });
});

describe("foldIcsLine", () => {
  it("leaves a line of 75 octets as it is and folds the 76th onto a continuation", () => {
    expect(foldIcsLine("x".repeat(75))).toBe("x".repeat(75));
    expect(foldIcsLine("x".repeat(76))).toBe(`${"x".repeat(75)}\r\n x`);
  });

  it("keeps every physical line within 75 octets, a continuation's space included", () => {
    const folded = foldIcsLine("y".repeat(300));
    for (const line of folded.split("\r\n")) expect(new TextEncoder().encode(line).length).toBeLessThanOrEqual(75);
    expect(folded.replace(/\r\n /g, "")).toBe("y".repeat(300));
  });

  it("counts UTF-8 bytes and never splits a multi-byte character", () => {
    // 74 ASCII bytes, then a 3-byte "€": it would end at byte 77, so it starts the next line whole.
    const folded = foldIcsLine(`${"a".repeat(74)}€b`);
    expect(folded).toBe(`${"a".repeat(74)}\r\n €b`);
    const emoji = foldIcsLine("🎉".repeat(40));
    for (const line of emoji.split("\r\n")) {
      expect(new TextEncoder().encode(line).length).toBeLessThanOrEqual(75);
      expect(line).not.toMatch(/\uFFFD/);
    }
    expect(emoji.replace(/\r\n /g, "")).toBe("🎉".repeat(40));
  });
});

describe("eventToIcs", () => {
  it("writes one all-day VEVENT, its DTEND the day after ends_on, with CRLF endings", () => {
    const ics = eventToIcs(kcd, { now: NOW });
    expect(ics.endsWith("\r\n")).toBe(true);
    expect(ics.replace(/\r\n/g, "")).not.toMatch(/\n/);
    const lines = unfold(ics).split("\r\n");
    expect(lines[0]).toBe("BEGIN:VCALENDAR");
    expect(lines).toContain("UID:ev-1@reliant-gtm");
    expect(lines).toContain("DTSTAMP:20261209T153000Z");
    expect(lines).toContain("DTSTART;VALUE=DATE:20260305");
    expect(lines).toContain("DTEND;VALUE=DATE:20260307");
    expect(lines).toContain("SUMMARY:KCD Florida");
    expect(lines).toContain("LOCATION:Miami Dade College\\, Miami\\, US");
    expect(lines).toContain("URL:https://kcd.example/florida");
    expect(lines.filter((l) => l === "BEGIN:VEVENT")).toHaveLength(1);
    const description = lines.find((l) => l.startsWith("DESCRIPTION:"))!;
    expect(description).toContain("https://kcd.example/cfp");
    expect(description).toContain("\\n");
    // The org's notes stay in Reliant.
    expect(ics).not.toContain("booth budget");
  });

  it("ends a one-day event (no ends_on) the next day, across a month end", () => {
    const ics = unfold(eventToIcs(create(GtmEventSchema, { id: "e", name: "Meetup", startsOn: "2026-02-28", online: true }), { now: NOW }));
    expect(ics).toContain("DTSTART;VALUE=DATE:20260228\r\nDTEND;VALUE=DATE:20260301");
    expect(ics).toContain("LOCATION:Online");
  });

  it("writes a timed event's instants in UTC", () => {
    const timed = create(GtmEventSchema, {
      id: "e2",
      name: "Talk; with, commas",
      startsOn: "2026-03-05",
      startsAt: timestampFromDate(new Date(Date.UTC(2026, 2, 5, 23, 0))),
      endsAt: timestampFromDate(new Date(Date.UTC(2026, 2, 6, 1, 30))),
    });
    const ics = unfold(eventToIcs(timed, { now: NOW }));
    expect(ics).toContain("DTSTART:20260305T230000Z");
    expect(ics).toContain("DTEND:20260306T013000Z");
    expect(ics).not.toContain("VALUE=DATE");
    expect(ics).toContain("SUMMARY:Talk\\; with\\, commas");
  });

  it("folds a long summary", () => {
    const ics = eventToIcs(create(GtmEventSchema, { id: "e3", name: "Ä".repeat(60), startsOn: "2026-03-05" }), { now: NOW });
    for (const line of ics.split("\r\n")) expect(new TextEncoder().encode(line).length).toBeLessThanOrEqual(75);
    expect(unfold(ics)).toContain(`SUMMARY:${"Ä".repeat(60)}`);
  });
});

describe("googleCalendarUrl", () => {
  it("prefills the name, the all-day dates (end exclusive), details and location", () => {
    const url = new URL(googleCalendarUrl(kcd));
    expect(url.origin + url.pathname).toBe("https://calendar.google.com/calendar/render");
    expect(url.searchParams.get("action")).toBe("TEMPLATE");
    expect(url.searchParams.get("text")).toBe("KCD Florida");
    expect(url.searchParams.get("dates")).toBe("20260305/20260307");
    expect(url.searchParams.get("location")).toBe("Miami Dade College, Miami, US");
    expect(url.searchParams.get("details")).toContain("https://kcd.example/florida");
  });
});

describe("icsFileName", () => {
  it("is the name, dashed", () => {
    expect(icsFileName({ name: "KCD Florida 2026!" })).toBe("kcd-florida-2026.ics");
    expect(icsFileName({ name: "—" })).toBe("event.ics");
  });
});
