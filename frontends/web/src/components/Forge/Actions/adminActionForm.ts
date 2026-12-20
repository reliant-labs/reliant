// Copyright (c) 2026 Reliant Labs

/**
 * An admin action's form, as data: the request message's JSON Schema (the
 * manifest forge generates from the rpc, buf.validate rules folded in) → the
 * fields the console draws with the workflow builder's renderer
 * (lib/jsonSchemaFields.ts + ProtoFieldRenderer, the CEL toggle off), the
 * checks a value must pass before it is sent, and the request JSON itself.
 *
 * Nothing here is authority. The control plane validates request_json
 * against the same schema, and the app re-checks its own buf.validate rules;
 * the form checks first only so a person learns what is wrong beside the
 * field instead of from a refusal.
 *
 * Field names. The manifest names request fields in `hidden_fields` and
 * `from_row` by their proto name (`order_id`), while a JSON Schema projected
 * for Connect JSON may key them by JSON name (`orderId`); both are matched.
 *
 * Hidden fields. `hidden` means "the operator does not type this: the row it
 * runs on provides it" (`from_row`), or it is optional and defaults. Opened
 * from the Admin actions area there is no row, so a hidden field that a row
 * would have filled is shown, saying which column fills it from Data; one
 * without `from_row` stays hidden and is left to its default.
 */

import { actionParamFields, paramToFieldValue, type ActionParamField } from "@/lib/jsonSchemaFields";
import { resolveLocalSchema, schemaProperties, schemaType, type JsonSchema } from "@/lib/jsonSchema";
import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsApi";

/** One field of an action's form. */
export interface AdminFormField extends ActionParamField {
  property: JsonSchema;
  /** The subject row's column that fills it from Data, when the action declares one. */
  fromRow?: string;
}

export interface AdminForm {
  /** The fields the operator fills, in the form's order (required first). */
  fields: AdminFormField[];
  /** Request fields the form fills itself: from the row it runs on. Never shown, always sent. */
  fixed: Record<string, unknown>;
  /** The schema is missing or not an object: the form cannot be drawn. */
  unrenderable: boolean;
}

/** `order_id`, `orderId` and `OrderId` name one field. */
export function fieldKey(name: string): string {
  return name.replace(/[_-]/g, "").toLowerCase();
}

function lookup<T>(map: Record<string, T>, name: string): T | undefined {
  const key = fieldKey(name);
  for (const [candidate, value] of Object.entries(map)) if (fieldKey(candidate) === key) return value;
  return undefined;
}

/**
 * The action's form. `row` is the subject row it runs on (the data browser's,
 * a later change); without one every field the operator must give is shown.
 */
export function adminActionForm(action: Pick<AdminActionView, "requestSchema" | "hiddenFields" | "fromRow">, row?: Record<string, unknown>): AdminForm {
  const schema = action.requestSchema && resolveLocalSchema(action.requestSchema);
  if (!schema || schemaType(schema) !== "object") return { fields: [], fixed: {}, unrenderable: true };
  const hidden = new Set(action.hiddenFields.map(fieldKey));
  const properties = new Map(schemaProperties(schema));
  const fixed: Record<string, unknown> = {};
  const fields: AdminFormField[] = [];
  for (const field of actionParamFields(schema, [], { reservedParams: new Set(), numericArraysAsJson: true })) {
    const fromRow = lookup(action.fromRow, field.name);
    const rowValue = fromRow && row ? row[fromRow] : undefined;
    if (rowValue !== undefined && rowValue !== null) {
      fixed[field.name] = asSchemaValue(properties.get(field.name), rowValue);
      if (hidden.has(fieldKey(field.name))) continue;
    } else if (hidden.has(fieldKey(field.name)) && !fromRow) {
      // Hidden and filled by no row: optional by lint, so its default applies.
      continue;
    }
    fields.push({
      ...field,
      // An admin form takes values, never {{ }} expressions.
      schema: { ...field.schema, celCapable: false, showCelModeToggle: false, description: describe(field, fromRow) },
      property: properties.get(field.name) ?? {},
      ...(fromRow ? { fromRow } : {}),
    });
  }
  return { fields, fixed, unrenderable: false };
}

/**
 * A row's value as the request field's JSON type: a Postgres bigint may read
 * as a number where the request's int64 is a JSON string, and a numeric text
 * column may fill an integer field. Anything that does not convert cleanly is
 * sent as it is, for the control plane's schema check to refuse by name.
 */
export function asSchemaValue(property: JsonSchema | undefined, value: unknown): unknown {
  const type = property ? schemaType(property) : undefined;
  if (type === "string" && (typeof value === "number" || typeof value === "boolean")) return String(value);
  if ((type === "integer" || type === "number") && typeof value === "string" && value.trim() !== "") {
    const n = Number(value);
    // A bigint past 2^53 stays text: a number would round it to another id.
    if (type === "integer" ? Number.isSafeInteger(n) : Number.isFinite(n)) return n;
  }
  return value;
}

function describe(field: ActionParamField, fromRow: string | undefined): string | undefined {
  const help = field.schema.description;
  if (!fromRow) return help;
  const where = `Run from a row in Data, it is that row's ${fromRow}.`;
  return help ? `${help} ${where}` : where;
}

/** Each field's starting value: the row's, else the schema's default. */
export function initialValues(form: AdminForm, row?: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const field of form.fields) {
    const fromRowValue = field.fromRow && row ? row[field.fromRow] : undefined;
    const value = fromRowValue ?? field.defaultValue;
    if (value !== undefined) out[field.name] = paramToFieldValue(field, value);
  }
  return out;
}

const isBlank = (value: unknown) => value === undefined || value === null || value === "" || (Array.isArray(value) && value.length === 0);

/** Admin inputs are literals, never workflow templates. Do not round numbers. */
function literalParam(field: AdminFormField, value: unknown): unknown {
  if (value === undefined || value === null || value === "") return undefined;
  switch (field.valueKind) {
    case "integer":
    case "number":
      return Number(value);
    case "boolean":
      return typeof value === "boolean" ? value : value === "true";
    case "list":
      return String(value).split(",").map((entry) => entry.trim()).filter(Boolean);
    case "json":
      try {
        return JSON.parse(String(value));
      } catch {
        // Keep incomplete input while editing; fieldError prevents submission.
        return String(value);
      }
    default:
      return String(value);
  }
}

function patternFails(pattern: string, value: string): boolean {
  try {
    return !new RegExp(pattern, "u").test(value);
  } catch {
    // A pattern this browser cannot compile is the server's to check.
    return false;
  }
}

/** Check structured JSON against the resolved message and item types. */
function structuredError(schema: JsonSchema, value: unknown, depth = 0): string | null {
  if (depth > 32) return null;
  const type = schemaType(schema);
  if (type === "array") {
    if (!Array.isArray(value)) return "Enter a JSON list.";
    for (const item of value) {
      const error = schema.items && structuredError(schema.items, item, depth + 1);
      if (error) return error;
    }
  } else if (type === "object") {
    if (typeof value !== "object" || value === null || Array.isArray(value)) return "Enter a JSON object.";
    const object = value as Record<string, unknown>;
    for (const name of schema.required ?? []) if (object[name] === undefined) return `${name}: Required.`;
    for (const [name, property] of schemaProperties(schema)) {
      if (object[name] === undefined) continue;
      const error = structuredError(property, object[name], depth + 1);
      if (error) return `${name}: ${error}`;
    }
  } else if (type === "integer" || type === "number") {
    if (typeof value !== "number" || !Number.isFinite(value)) return "Enter a number.";
    if (type === "integer" && !Number.isInteger(value)) return "Enter a whole number.";
    if (schema.minimum !== undefined && value < schema.minimum) return `At least ${schema.minimum}.`;
    if (schema.maximum !== undefined && value > schema.maximum) return `At most ${schema.maximum}.`;
  } else if (type === "string") {
    if (typeof value !== "string") return "Enter a string.";
    if (schema.minLength !== undefined && value.length < schema.minLength) return `At least ${schema.minLength} characters.`;
    if (schema.maxLength !== undefined && value.length > schema.maxLength) return `At most ${schema.maxLength} characters.`;
    if (schema.pattern && patternFails(schema.pattern, value)) return "Doesn't match the expected format.";
  } else if (type === "boolean" && typeof value !== "boolean") return "Enter a boolean.";
  if (schema.enum && !schema.enum.includes(value)) return "Pick one of the options.";
  return null;
}

/** What is wrong with one field's value, or null. `value` is the renderer's control value. */
export function fieldError(field: AdminFormField, value: unknown): string | null {
  if (isBlank(value)) return field.required ? "Required." : null;
  const property = field.property;
  const param = literalParam(field, value);
  switch (field.valueKind) {
    case "integer":
    case "number": {
      if (typeof param !== "number" || !Number.isFinite(param)) return "Enter a number.";
      if (field.valueKind === "integer" && !Number.isInteger(param)) return "Enter a whole number.";
      if (property.minimum !== undefined && param < property.minimum) return `At least ${property.minimum}.`;
      if (property.maximum !== undefined && param > property.maximum) return `At most ${property.maximum}.`;
      return null;
    }
    case "json": {
      try {
        return structuredError(property, JSON.parse(String(value)));
      } catch {
        return "Not valid JSON.";
      }
    }
    case "string": {
      const text = String(param);
      if (Array.isArray(property.enum) && property.enum.length > 0 && !property.enum.map(String).includes(text)) return "Pick one of the options.";
      if (property.minLength !== undefined && text.length < property.minLength) return `At least ${property.minLength} characters.`;
      if (property.maxLength !== undefined && text.length > property.maxLength) return `At most ${property.maxLength} characters.`;
      if (typeof property.pattern === "string" && patternFails(property.pattern, text)) return "Doesn't match the expected format.";
      return null;
    }
    default:
      return null;
  }
}

/** Every field's problem, by field name; empty when the form can be sent. */
export function formErrors(form: AdminForm, values: Record<string, unknown>): Record<string, string> {
  const out: Record<string, string> = {};
  for (const field of form.fields) {
    const error = fieldError(field, values[field.name]);
    if (error) out[field.name] = error;
  }
  return out;
}

/**
 * The request message as Connect JSON: the fixed fields, then each field the
 * operator set, converted to its JSON type. Unset fields are left out, so the
 * app sees its proto defaults. Stable for one input: the operator token binds
 * the sha256 of these exact bytes.
 */
export function requestJson(form: AdminForm, values: Record<string, unknown>): string {
  const body: Record<string, unknown> = { ...form.fixed };
  for (const field of form.fields) {
    const param = literalParam(field, values[field.name]);
    if (param !== undefined) body[field.name] = param;
  }
  return JSON.stringify(body);
}

/** The JSON Schema annotation forge stamps on a `debug_redact` or `(forge.v1.admin_field).redact` field. */
export const REDACT_ANNOTATION = "x-forge-redact";

/**
 * The response fields the app and the control plane redact, as dotted paths
 * (`card.number`; an array's element fields as `items.secret`). A redacted
 * field arrives cleared, so without this list the result would show it as
 * simply absent: the view shows it as redacted instead.
 */
export function redactedPaths(schema: JsonSchema | undefined, prefix = "", depth = 0): string[] {
  if (!schema || depth > 8) return [];
  if (depth === 0) schema = resolveLocalSchema(schema);
  const out: string[] = [];
  for (const [name, property] of schemaProperties(schema)) {
    const path = prefix ? `${prefix}.${name}` : name;
    if ((property as Record<string, unknown>)[REDACT_ANNOTATION] === true) {
      out.push(path);
      continue;
    }
    const inner = schemaType(property) === "array" ? property.items : property;
    if (inner && schemaType(inner) === "object") out.push(...redactedPaths(inner, path, depth + 1));
  }
  return out;
}

/** Whether `path` (dotted, array indexes dropped) is one of `redacted`, matched by field key. */
export function isRedactedPath(redacted: readonly string[], path: readonly string[]): boolean {
  const key = path.map(fieldKey).join(".");
  return redacted.some((candidate) => candidate.split(".").map(fieldKey).join(".") === key);
}

/** What the confirm step asks for, from what the server will require. */
export interface ConfirmPolicy {
  /** Type the environment's name: the action asks for it, or it is dangerous (which forces it). */
  typed: boolean;
  reasonRequired: boolean;
}

export function confirmPolicy(action: Pick<AdminActionView, "confirm" | "dangerous" | "reason">): ConfirmPolicy {
  return { typed: action.confirm === "typed" || action.dangerous, reasonRequired: action.reason === "required" };
}

/** The server's bound on reason (InvokeAdminActionRequest.reason max_len). */
export const ADMIN_REASON_MAX = 512;

/** Whether the confirm step's answers satisfy the policy: the typed name matches exactly, a required reason is given. */
export function canConfirm(policy: ConfirmPolicy, envName: string, typed: string, reason: string): boolean {
  if (policy.typed && typed.trim() !== envName) return false;
  const trimmed = reason.trim();
  if (trimmed.length > ADMIN_REASON_MAX) return false;
  return !policy.reasonRequired || trimmed.length > 0;
}

/** A fresh idempotency key for one attempt. */
export function newIdempotencyKey(): string {
  const c = globalThis.crypto;
  if (c && typeof c.randomUUID === "function") return c.randomUUID();
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}
