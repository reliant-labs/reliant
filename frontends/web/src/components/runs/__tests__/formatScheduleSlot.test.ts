// Copyright (c) 2026 Reliant Labs

import { describe, expect, it } from "vitest";

import { formatScheduleSlot } from "../TriggerCard";

describe("formatScheduleSlot: a `timezone: owner` schedule", () => {
  // 14:00Z is 09:00 in Chicago (UTC-5) on this date.
  const iso = "2026-10-02T14:00:00Z";

  it("shows the slot in the person's zone and names it as theirs", () => {
    expect(formatScheduleSlot(iso, "owner", "America/Chicago")).toMatch(/09:00 · Your time zone \(America\/Chicago\)$/);
    expect(formatScheduleSlot(iso, "owner", "")).toMatch(/14:00 · Your time zone \(UTC until set\)$/);
  });

  it("claims no zone before the person's is read", () => {
    expect(formatScheduleSlot(iso, "owner")).not.toMatch(/owner|zone/);
  });
});
