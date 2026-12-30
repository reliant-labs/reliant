import { toJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import { ValueSchema } from "@bufbuild/protobuf/wkt";
import type { PresetInfo } from "../gen/reliant/v1/preset_pb";
import type { Input } from "../gen/reliant/v1/workflow_v2_pb";
import type { ModelInfo } from "../gen/reliant/v1/catalog_pb";

export function modeInput(inputs: Record<string, Input> | undefined) {
  for (const [name, input] of Object.entries(inputs ?? {})) {
    if (input.config.case !== "enumInput") continue;
    const config = input.config.value;
    const values = config.enumValues;
    if (
      !config.multi &&
      config.base?.ui === "toolbar" &&
      values.includes("auto") &&
      (values.includes("manual") || values.includes("plan"))
    ) {
      const choices = values.filter((value) => value !== "auto");
      if (choices.length >= 2)
        return {
          name,
          choices,
          defaultValue: config.default ? toJson(ValueSchema, config.default) : undefined,
        };
    }
  }
  return null;
}

export function presetParams(preset: PresetInfo): Record<string, JsonValue> {
  return Object.fromEntries(
    Object.entries(preset.params).map(([key, value]) => {
      const json = toJson(ValueSchema, value);
      return [key, key === "model" && typeof json === "string" && json ? { id: json } : json];
    }),
  );
}

/** Match the web composer's first model input, including one-level groups. */
export function modelInputPath(inputs: Record<string, Input> | undefined): string[] | null {
  for (const [name, input] of Object.entries(inputs ?? {})) {
    if (input.type === "group" && input.config.case === "groupInput") {
      for (const [child, nested] of Object.entries(input.config.value.inputs)) {
        if (nested.type === "model") return [name, child];
      }
    } else if (input.type === "model") return [name];
  }
  return null;
}

/** Preserve web's model-independent overrides and supported thinking level. */
export function selectedModelValue(
  current: JsonValue | undefined,
  selector: JsonValue,
  model: ModelInfo,
): JsonValue {
  if (!selector || typeof selector !== "object" || Array.isArray(selector)) return selector;
  const previous = current && typeof current === "object" && !Array.isArray(current) ? current : {};
  const next = { ...selector };
  if (typeof previous.temperature === "number") next.temperature = previous.temperature;
  if (
    typeof previous.thinking_level === "string" &&
    model.supportedThinkingLevels.includes(previous.thinking_level)
  ) {
    next.thinking_level = previous.thinking_level;
  }
  if (
    previous.id === selector.id &&
    JSON.stringify(previous.providers ?? []) === JSON.stringify(selector.providers ?? []) &&
    typeof previous.compaction_threshold === "number"
  ) {
    next.compaction_threshold = previous.compaction_threshold;
  }
  return next;
}

/** Preserve sibling group inputs when sending a grouped model override. */
export function modelOverride(
  path: string[],
  value: JsonValue,
  params?: JsonObject,
): Record<string, JsonValue> {
  if (path.length === 1) return { [path[0]]: value };
  const existing = params?.[path[0]];
  const group =
    existing && typeof existing === "object" && !Array.isArray(existing) ? existing : {};
  return { [path[0]]: { ...group, [path[1]]: value } };
}
