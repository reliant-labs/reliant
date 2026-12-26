// Copyright (c) 2026 Reliant Labs

/**
 * The signed-in person's time zone setting, and the schedule wording that
 * needs it. Every surface that shows a schedule reads it here, so a
 * `timezone: owner` schedule names the same zone everywhere.
 */

import { useCallback } from "react";

import { useListSettings } from "@/hooks/settings-service-hooks_gen";
import { describeSchedule, type ScheduleText } from "@/lib/cronText";
import { TIME_ZONE_SETTING_KEY } from "@/lib/timeZone";

/** The setting: a zone, "" when unset, undefined while it is not known. */
export function useOwnerTimeZone(): string | undefined {
  return useListSettings(
    {},
    {
      staleTime: 60_000,
      select: (response) => response.settings.find((setting) => setting.key === TIME_ZONE_SETTING_KEY)?.value ?? "",
    },
  ).data;
}

/** describeSchedule, naming the person's zone for a `timezone: owner` schedule. */
export function useDescribeSchedule(): (schedule: ScheduleText) => string {
  const ownerZone = useOwnerTimeZone();
  return useCallback((schedule: ScheduleText) => describeSchedule(schedule, ownerZone), [ownerZone]);
}
