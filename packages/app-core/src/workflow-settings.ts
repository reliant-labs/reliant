// Copyright (c) 2025 Reliant Labs

/** The extra chat settings page groups flat input names by their first dot. */
export interface WorkflowSettingsGroup<T> {
  group: string;
  label: string;
  params: [string, T][];
}

/**
 * Group visible extra settings without changing their flat names. The caller
 * adapts its own input schema to a UI mode; wire/proto decoding stays local.
 */
export function groupWorkflowSettings<T extends { type?: string }>(
  inputs: Record<string, T>,
  excludedNames: readonly string[],
  getUI: (input: T) => string | undefined,
): WorkflowSettingsGroup<T>[] {
  const excluded = new Set(excludedNames);
  const groups = new Map<string, [string, T][]>();
  for (const [name, input] of Object.entries(inputs)) {
    if (excluded.has(name) || getUI(input) === "hidden") continue;
    if (input.type === "message" || input.type === "attachments" || input.type === "tools" || input.type === "preset") continue;
    const dot = name.indexOf(".");
    const group = dot > 0 ? name.substring(0, dot) : "";
    const params = groups.get(group) ?? [];
    params.push([name, input]);
    groups.set(group, params);
  }
  return Array.from(groups.entries())
    .sort((a, b) => a[0] === "" ? -1 : b[0] === "" ? 1 : a[0].localeCompare(b[0]))
    .map(([group, params]) => ({ group, label: group || "Inputs", params }));
}

/** Match the chat settings display: null and undefined fall back, false and 0 do not. */
export function workflowSettingValue(
  values: Record<string, unknown>,
  name: string,
  defaultValue: unknown,
): unknown {
  return values[name] ?? defaultValue;
}
