// Copyright (c) 2026 Reliant Labs

/**
 * The one side effect of onboarding's daily brief offer, run by a terminal
 * step once CompleteOnboarding has succeeded: with `plan.brief` "on", create
 * the person's brief trigger (lib/dailyBrief.ts) in the project onboarding
 * landed them in, at 08:00 on weekdays in their browser's time zone, reading
 * Reliant's own runs and whichever of Gmail and Calendar they have connected.
 *
 * Best effort, and never a reason onboarding fails: a brief that could not be
 * created is one Settings › Daily brief can turn on later, so an error is
 * logged and reported in the result. It creates nothing when the person
 * already has a brief trigger, so a retried terminal step does not make two.
 * It provisions no machine (the trigger has none), so it cannot trip the
 * returning-user heal that a daemon made mid-flow does (onboarding-flow skill).
 */

import { ConnectionService } from "@/gen/reliant/v1/connection_pb";
import { TriggerService } from "@/gen/reliant/v1/trigger_pb";
import { connectionFromProto } from "@/hooks/connection-queries";
import { definitionToProto, triggerFromProto } from "@/hooks/trigger-model";
import { connectClient } from "@/lib/connect";
import { defaultBriefTime, findBriefTrigger, newBriefDefinition, onboardingBriefSections, withBriefSections } from "@/lib/dailyBrief";
import { logger } from "@/lib/logger";
import type { LaunchPlan } from "./types";

export type BriefApplyResult = "skipped" | "exists" | "created" | "failed";

export async function applyBriefChoice(plan: Partial<LaunchPlan>, projectId: string | undefined): Promise<BriefApplyResult> {
  if (plan.brief !== "on" || !projectId) return "skipped";
  try {
    const triggers = connectClient(TriggerService);
    const existing = findBriefTrigger((await triggers.listTriggers({})).triggers.map(triggerFromProto));
    if (existing) return "exists";

    // The connections decide which outside sources start on; failing to read
    // them leaves the brief on Reliant's runs alone.
    const connections = await connectClient(ConnectionService)
      .listConnections({})
      .then((r) => r.connections.map(connectionFromProto))
      .catch(() => []);
    const definition = newBriefDefinition({
      projectId,
      time: defaultBriefTime(),
      params: withBriefSections({}, onboardingBriefSections(connections)),
    });
    await triggers.createTrigger({ trigger: definitionToProto(definition) });
    return "created";
  } catch (err) {
    logger.warn("[Onboarding] daily brief trigger not created; Settings › Daily brief can turn it on", err);
    return "failed";
  }
}
