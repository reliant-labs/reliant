// Copyright (c) 2025 Reliant Labs
import {
  groupWorkflowSettings,
  workflowSettingValue,
} from "@reliantlabs/app-core/workflow-settings";
import type { Input } from "../gen/reliant/v1/workflow_v2_pb";

export type WorkflowScalarValue = boolean | number | string;

const protectedInputs = new Set([
  "project_path",
  "worktree_path",
  "worktree_branch",
  "chat_id",
  "workflow_id",
  "unique_activity_id",
  "spawned_by",
  "session_daemon_id",
  "machine_pool",
  "unattended",
]);

/** Eligible root fields only; runtime-owned, model and mode inputs have their own controls. */
export function rootScalarInputs(inputs: Record<string, Input>, mode?: string, model?: string) {
  return Object.fromEntries(
    Object.entries(inputs).filter(
      ([name, input]) =>
        !name.includes(".") &&
        !name.startsWith("_") &&
        !protectedInputs.has(name) &&
        name !== "model" &&
        name !== mode &&
        name !== model &&
        input.type !== "group",
    ),
  );
}

export function eligibleWorkflowScalars(inputs: Record<string, Input>) {
  return Object.fromEntries(nativeWorkflowSettings(inputs, []).flatMap((group) => group.params));
}

type BaseField = { ui?: string; description?: string };
type TextField = BaseField & {
  type: "string";
  defaultValue?: string;
  minLength?: number;
  maxLength?: number;
};
type NumberField = BaseField & {
  type: "number";
  defaultValue?: number;
  min?: number;
  max?: number;
};
export type WorkflowScalarField =
  | TextField
  | NumberField
  | (BaseField & { type: "boolean"; defaultValue?: boolean })
  | (BaseField & { type: "enum"; defaultValue?: string | null; options: string[] });

function scalarField(name: string, input: Input): WorkflowScalarField | undefined {
  const config = input.config;
  const { base } = config.value ?? {};
  const common = { ui: base?.ui, description: base?.description };
  switch (config.case) {
    case "booleanInput":
      if (input.type === "boolean")
        return { ...common, type: "boolean", defaultValue: config.value.default };
      break;
    case "numberInput": {
      const { min, max, default: defaultValue } = config.value;
      if (
        input.type !== "number" ||
        [min, max, defaultValue].some((v) => v !== undefined && !Number.isFinite(v))
      )
        break;
      if (min !== undefined && max !== undefined && min > max) break;
      return { ...common, type: "number", min, max, defaultValue };
    }
    case "stringInput": {
      const { pattern, minLength, maxLength, default: defaultValue } = config.value;
      // Server patterns use Go regexp, not JavaScript regular expressions.
      if (input.type !== "string" || pattern) break;
      if ((minLength ?? 0) < 0 || (maxLength ?? 0) < 0) break;
      if (minLength !== undefined && maxLength !== undefined && minLength > maxLength) break;
      return { ...common, type: "string", minLength, maxLength, defaultValue };
    }
    case "enumInput": {
      const { multi, enumValues, default: initial } = config.value;
      // Thinking options depend on the selected model, not the static schema.
      if (
        input.type !== "enum" ||
        multi ||
        !enumValues.length ||
        name.split(".").at(-1) === "thinking_level"
      )
        break;
      const fallback = initial?.kind;
      if (initial && fallback?.case !== "stringValue" && fallback?.case !== "nullValue") break;
      if (fallback?.case === "stringValue" && !enumValues.includes(fallback.value)) break;
      const defaultValue =
        fallback?.case === "stringValue"
          ? fallback.value
          : fallback?.case === "nullValue"
            ? null
            : undefined;
      return { ...common, type: "enum", options: [...new Set(enumValues)], defaultValue };
    }
  }
  return undefined;
}

/**
 * Match web's one-level group placement. These are display keys, not an RPC
 * representation. Omit hidden groups and unsupported fields rather than
 * treating their schema as a text input or writing grouped overrides here.
 */
export function nativeWorkflowSettings(
  inputs: Record<string, Input>,
  excludedNames: readonly string[],
) {
  const flat = new Map<string, WorkflowScalarField>();
  const add = (name: string, input: Input) => {
    const field = scalarField(name, input);
    if (field) flat.set(name, field);
  };
  for (const [name, input] of Object.entries(inputs)) {
    if (input.type === "group" && input.config.case === "groupInput") {
      if (input.config.value.base?.ui === "hidden") continue;
      for (const [child, nested] of Object.entries(input.config.value.inputs))
        add(`${name}.${child}`, nested);
    } else {
      add(name, input);
    }
  }
  return groupWorkflowSettings(Object.fromEntries(flat), excludedNames, (field) => field.ui);
}

/** Validate an explicit scalar against the current supported schema. */
function scalarError(field: WorkflowScalarField, value: unknown): string | undefined {
  switch (field.type) {
    case "boolean":
      return typeof value === "boolean" ? undefined : "Enter a boolean.";
    case "enum":
      return typeof value === "string" && field.options.includes(value)
        ? undefined
        : "Choose an option.";
    case "number":
      if (typeof value !== "number" || !Number.isFinite(value)) return "Enter a finite number.";
      if (field.min !== undefined && value < field.min) return `Enter ${field.min} or greater.`;
      if (field.max !== undefined && value > field.max) return `Enter ${field.max} or less.`;
      return undefined;
    case "string": {
      if (typeof value !== "string") return "Enter text.";
      // Go's len(string) counts UTF-8 bytes, including replacement for unpaired surrogates.
      let bytes = 0;
      for (const char of value) {
        const code = char.codePointAt(0)!;
        bytes += code <= 0x7f ? 1 : code <= 0x7ff ? 2 : code <= 0xffff ? 3 : 4;
      }
      if (field.minLength !== undefined && bytes < field.minLength)
        return `Use at least ${field.minLength} UTF-8 bytes.`;
      if (field.maxLength !== undefined && bytes > field.maxLength)
        return `Use at most ${field.maxLength} UTF-8 bytes.`;
      return undefined;
    }
  }
}

export function validWorkflowScalar(
  field: WorkflowScalarField,
  value: unknown,
): value is WorkflowScalarValue {
  return scalarError(field, value) === undefined;
}

/** Resolve for display only; never materialize a default in the caller's values. */
export function nativeWorkflowSettingValue(
  values: Readonly<Record<string, unknown>>,
  name: string,
  field: WorkflowScalarField,
): WorkflowScalarValue | undefined {
  const value = workflowSettingValue(values, name, field.defaultValue);
  return validWorkflowScalar(field, value) ? value : undefined;
}

type TextEdit = { value: number | string } | { error: string };

/** Validate explicit text edits. Clearing an override is a separate action. */
export function parseWorkflowSettingText(field: TextField | NumberField, text: string): TextEdit {
  if (field.type === "number") {
    const trimmed = text.trim();
    const number = /^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(trimmed)
      ? Number(trimmed)
      : NaN;
    const error = scalarError(field, number);
    return error ? { error } : { value: number };
  }
  const error = scalarError(field, text);
  return error ? { error } : { value: text };
}
