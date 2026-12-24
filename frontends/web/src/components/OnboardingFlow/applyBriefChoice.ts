// Copyright (c) 2026 Reliant Labs

/**
 * The one side effect of onboarding's daily brief offer, run by a terminal
 * step once CompleteOnboarding has succeeded: the answer goes to the server
 * (TriggerService.ChooseDailyBrief), which owns the brief's definition.
 * "on" creates the person's brief trigger in the project onboarding landed
 * them in, at 08:00 on weekdays in their browser's time zone, reading
 * Reliant's own runs and whichever of Gmail and Calendar they have connected
 * (internal/handlers/trigger/daily_brief.go). "off" records that they turned
 * it off, so the server never turns it on for them later.
 *
 * Best effort, and never a reason onboarding fails: a brief that could not be
 * created is one Settings › Daily brief can turn on later, so an error is
 * logged and reported in the result. The server creates nothing when the
 * person already has a brief trigger, so a retried terminal step does not
 * make two. It provisions no machine (the trigger has none), so it cannot
 * trip the returning-user heal that a daemon made mid-flow does
 * (onboarding-flow skill).
 */

import { TriggerService } from "@/gen/reliant/v1/trigger_pb";
import { connectClient } from "@/lib/connect";
import { localTimezone } from "@/lib/dailyBrief";
import { logger } from "@/lib/logger";
import type { LaunchPlan } from "./types";

export type BriefApplyResult = "skipped" | "off" | "exists" | "created" | "failed";

export async function applyBriefChoice(plan: Partial<LaunchPlan>, projectId: string | undefined): Promise<BriefApplyResult> {
  const on = plan.brief === "on";
  if (!on && plan.brief !== "off") return "skipped";
  if (on && !projectId) return "skipped";
  try {
    const res = await connectClient(TriggerService).chooseDailyBrief({ on, projectId: projectId ?? "", timezone: localTimezone() });
    if (!on) return "off";
    return res.created ? "created" : "exists";
  } catch (err) {
    logger.warn("[Onboarding] daily brief choice not saved; Settings › Daily brief can change it", err);
    return "failed";
  }
}
