// Copyright (c) 2025 Reliant Labs

/**
 * A stored trigger's events view: the newest events its source keeps of the
 * types it listens to (Reliant Cloud's platform events), each with what the
 * trigger did when it received it — the run it started, the skip and why —
 * and, beside it, what its definition decides today. An event a poll never
 * delivered to it says so, with the step that kept it out.
 *
 * It is the same PreviewTriggerMatches answer the trigger editor shows, read
 * for the stored trigger, so the two never disagree.
 */

import type { Trigger } from "@/hooks/trigger-model";
import { useTriggerMatches } from "@/hooks/trigger-queries";
import { PLATFORM_EVENTS_INTEGRATION } from "@/lib/platformEvents";
import { TriggerMatchPreview } from "./TriggerMatchPreview";

/** The integration a stored trigger's events come from, when it is an app event trigger. */
export function triggerIntegration(trigger: Pick<Trigger, "source">): string | undefined {
  const source = trigger.source;
  if (source.kind !== "passthrough" || source.arm.case !== "integration") return undefined;
  return source.arm.value.integration || undefined;
}

/** Whether a stored trigger has an events view: its source keeps a history to read. */
export function hasTriggerEvents(trigger: Pick<Trigger, "source">): boolean {
  return triggerIntegration(trigger) === PLATFORM_EVENTS_INTEGRATION;
}

export function TriggerEvents({ trigger }: { trigger: Trigger }) {
  const matches = useTriggerMatches({ triggerId: trigger.id });
  return (
    <div data-testid="trigger-events">
      <TriggerMatchPreview
        integration={triggerIntegration(trigger) ?? PLATFORM_EVENTS_INTEGRATION}
        preview={matches}
        showRecorded
        title="Recent events"
      />
    </div>
  );
}
