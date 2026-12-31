import { activityStepLabelFormatter } from "@reliantlabs/app-core/activity-step-label";

/** Parse only complete, bounded input objects; never use a raw streaming fragment as a label. */
export function activityStepLabels(name: string, input?: string): { label: string; liveLabel: string } {
  let fields: Record<string, unknown> | undefined;
  if (input && input.length <= 64_000) {
    try {
      const value: unknown = JSON.parse(input);
      if (value && typeof value === "object" && !Array.isArray(value)) fields = value as Record<string, unknown>;
    } catch {
      // Partial or malformed tool input is not displayable.
    }
  }
  try {
    const label = activityStepLabelFormatter(name, fields);
    return { label: label("done"), liveLabel: label("live") };
  } catch {
    // Malformed field types must not take down the conversation.
    const label = activityStepLabelFormatter(name, undefined);
    return { label: label("done"), liveLabel: label("live") };
  }
}

export function activityStepLabel(name: string, input?: string, phase: "live" | "done" = "done"): string {
  const labels = activityStepLabels(name, input);
  return phase === "live" ? labels.liveLabel : labels.label;
}
