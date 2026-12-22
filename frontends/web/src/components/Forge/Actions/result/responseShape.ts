// Copyright (c) 2026 Reliant Labs

/**
 * An admin action's response, read as fields a result view can lay out: which
 * are plain values, which are nested messages, which are lists of rows, and
 * how each value reads as text. Free of React.
 *
 * Nothing here knows any app. Every rule is keyed on what forge's manifest
 * schema carries (type, format, enum, `$ref`, `title` = the proto field name,
 * `x-forge-redact`) and on protojson's encoding: int64 is a string, and a
 * field at its default is absent, so an absent count is 0 and an absent flag
 * is "No", while an absent `optional` field is not set.
 *
 * Nothing here throws on a response that does not fit. A field the schema
 * does not declare (a newer app, a missing schema) is read from the values
 * themselves, and a value that is not what its schema says is shown as JSON.
 *
 * Order. The manifest's schemas have sorted keys, so the proto's field order
 * is not known: fields are put in reading order instead (fieldRank), what
 * names the row first, its timestamps last.
 */

import { schemaProperties, schemaType, type JsonSchema } from "@/lib/jsonSchema";

import { fieldKey, REDACT_ANNOTATION } from "../adminActionForm";

export type FieldKind = "text" | "id" | "number" | "money" | "bool" | "datetime" | "enum" | "strings" | "message" | "list" | "json";

export interface ResultField {
  /** The key in the response JSON. */
  key: string;
  /** The proto field name (the schema's `title`), else the key in snake case. */
  name: string;
  label: string;
  /** The field's own comment. UNTRUSTED: shown as text. */
  description?: string;
  kind: FieldKind;
  /** The field's schema, its `$ref` followed and its null alternative dropped. */
  schema: JsonSchema;
  /** An `optional` field: absent means not set, never its zero. */
  nullable: boolean;
  redacted: boolean;
}

export type Row = Record<string, unknown>;

export function isRow(value: unknown): value is Row {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

// ── Reading the schema ──────────────────────────────────────────────────────

const MAX_REFS = 32;

/**
 * `schema` with its local `$ref` followed (keywords beside the `$ref` win) and
 * a `null` alternative dropped. One level only, resolved as the view descends:
 * a recursive message has no finite expansion, but its values are finite.
 */
export function resolveNode(root: JsonSchema | undefined, schema: JsonSchema | undefined): { schema: JsonSchema; nullable: boolean } {
  let current: JsonSchema = schema ?? {};
  let nullable = false;
  for (let i = 0; i < MAX_REFS; i++) {
    if (current.$ref) {
      const { $ref, ...beside } = current;
      const target = definition(root, $ref);
      current = target ? { ...target, ...beside } : beside;
      continue;
    }
    const alternatives = current.oneOf ?? current.anyOf;
    if (Array.isArray(alternatives) && !current.type) {
      const real = alternatives.filter((option) => isRow(option) && option.type !== "null");
      nullable ||= real.length < alternatives.length;
      // A double is `oneOf: [number, "NaN" | "Infinity" | …]`; any other union has no one type.
      const pick = real.length === 1 || (real.length > 1 && schemaType(real[0]) === "number") ? real[0] : undefined;
      const { oneOf: _oneOf, anyOf: _anyOf, ...beside } = current;
      if (!pick) return { schema: beside, nullable };
      current = { ...pick, ...beside };
      continue;
    }
    break;
  }
  if (Array.isArray(current.type) && current.type.includes("null")) nullable = true;
  return { schema: current, nullable };
}

function definition(root: JsonSchema | undefined, ref: string): JsonSchema | undefined {
  const name = /^#\/\$defs\/(.+)$/.exec(ref)?.[1];
  if (!root?.$defs || !name) return undefined;
  const key = name.replace(/~1/g, "/").replace(/~0/g, "~");
  const target = Object.prototype.hasOwnProperty.call(root.$defs, key) ? root.$defs[key] : undefined;
  return isRow(target) ? (target as JsonSchema) : undefined;
}

function snake(key: string): string {
  return key.replace(/([a-z0-9])([A-Z])/g, "$1_$2").toLowerCase();
}

const ACRONYMS: Record<string, string> = { id: "ID", url: "URL", ip: "IP", pdf: "PDF", api: "API", usd: "USD" };

/** `subscription_status` → "Subscription status", `created_at` → "Created", `total_cents` → "Total". */
export function labelOf(name: string): string {
  const words = name.split("_").filter(Boolean);
  if (words.length > 1 && (words[words.length - 1] === "cents" || words[words.length - 1] === "at")) words.pop();
  if (words.length === 0) return name;
  return words.map((word, index) => ACRONYMS[word] ?? (index === 0 ? word[0].toUpperCase() + word.slice(1) : word)).join(" ");
}

function kindOf(name: string, schema: JsonSchema, root: JsonSchema | undefined): FieldKind {
  switch (schemaType(schema)) {
    case "array": {
      const type = schemaType(resolveNode(root, schema.items).schema);
      if (type === "object") return "list";
      return type === undefined || type === "array" ? "json" : "strings";
    }
    case "object":
      // A map or a Struct has no declared fields to lay out.
      return !schema.properties && schema.additionalProperties ? "json" : "message";
    case "boolean":
      return "bool";
    case "integer":
    case "number":
      return numericKind(name);
    case "string":
      if (Array.isArray(schema.enum)) return "enum";
      if (schema.format === "date-time") return "datetime";
      if (/^u?int64$/.test(schema.format ?? "")) return numericKind(name);
      return name === "id" || name.endsWith("_id") ? "id" : "text";
    default:
      return "json";
  }
}

function numericKind(name: string): FieldKind {
  if (name === "id" || name.endsWith("_id")) return "id";
  return name.endsWith("_cents") ? "money" : "number";
}

/** A schema for a value nothing declares: enough to lay it out. */
function inferSchema(values: readonly unknown[]): JsonSchema {
  const value = values.find((v) => v !== undefined && v !== null);
  if (Array.isArray(value)) return { type: "array", items: inferSchema(value) };
  if (isRow(value)) return { type: "object", properties: {} };
  switch (typeof value) {
    case "string":
      return { type: "string" };
    case "number":
      return { type: "number" };
    case "boolean":
      return { type: "boolean" };
    default:
      return {};
  }
}

/** How many rows are read for fields the schema does not declare. */
const SAMPLE_ROWS = 200;

/**
 * A message's fields in reading order: the schema's, then any the values hold
 * that it does not declare. `values` are the messages about to be drawn.
 */
export function fieldsOf(root: JsonSchema | undefined, message: JsonSchema | undefined, values: readonly unknown[]): ResultField[] {
  const fields: ResultField[] = [];
  const declared = new Set<string>();
  for (const [key, property] of schemaProperties(message)) {
    const name = property.title && /^[a-z][a-z0-9_]*$/.test(property.title) ? property.title : snake(key);
    const { schema, nullable } = resolveNode(root, property);
    const redacted = (schema as Record<string, unknown>)[REDACT_ANNOTATION] === true;
    declared.add(fieldKey(key)).add(fieldKey(name));
    fields.push({
      key,
      name,
      label: labelOf(name),
      description: property.description,
      // A redacted message or list has nothing to lay out: it reads "Redacted" like any other value.
      kind: redacted ? "text" : kindOf(name, schema, root),
      schema,
      nullable,
      redacted,
    });
  }
  const unknown = new Map<string, unknown[]>();
  for (const value of values.slice(0, SAMPLE_ROWS)) {
    if (!isRow(value)) continue;
    for (const [key, child] of Object.entries(value)) {
      if (!declared.has(fieldKey(key))) unknown.set(key, [...(unknown.get(key) ?? []), child]);
    }
  }
  for (const [key, samples] of unknown) {
    const schema = inferSchema(samples);
    const name = snake(key);
    fields.push({ key, name, label: labelOf(name), kind: kindOf(name, schema, root), schema, nullable: true, redacted: false });
  }
  return fields.sort((a, b) => fieldRank(a) - fieldRank(b) || a.name.localeCompare(b.name));
}

const NAMES = ["name", "title", "display_name", "label", "email", "slug", "code", "number", "key"];
const STATES = /(^|_)(status|state|phase|role|kind|type|tier)$/;

/** Where a field reads in its row: what identifies it, its state, its figures, then references, what is withheld, and times. */
export function fieldRank(field: Pick<ResultField, "name" | "kind" | "redacted">): number {
  const { name, kind } = field;
  if (field.redacted) return 9;
  if (name === "id") return 0;
  if (NAMES.includes(name)) return 1 + NAMES.indexOf(name) / 100;
  if (kind === "enum" || STATES.test(name)) return 2;
  switch (kind) {
    case "money":
      return 3;
    case "number":
      return 4;
    case "text":
    case "strings":
      return 5;
    case "bool":
      return 6;
    case "message":
    case "list":
      return 7;
    case "id":
      return 8;
    case "json":
      return 9;
    default:
      return name.startsWith("created") ? 10 : /^(updated|deleted)/.test(name) ? 12 : 11;
  }
}

/** A row's value for a field: under its JSON name, its proto name, or either's other spelling. */
export function valueOf(row: unknown, field: Pick<ResultField, "key" | "name">): unknown {
  if (!isRow(row)) return undefined;
  if (Object.prototype.hasOwnProperty.call(row, field.key)) return row[field.key];
  if (Object.prototype.hasOwnProperty.call(row, field.name)) return row[field.name];
  const wanted = fieldKey(field.name);
  const key = Object.keys(row).find((candidate) => fieldKey(candidate) === wanted);
  return key === undefined ? undefined : row[key];
}

/** What the field is for this value: its kind, or "json" when the value is not what the schema says. */
export function kindFor(field: ResultField, value: unknown): FieldKind {
  if (value === undefined || value === null || field.redacted) return field.kind;
  if (field.kind === "message") return isRow(value) ? "message" : "json";
  if (field.kind === "list") return Array.isArray(value) && value.every(isRow) ? "list" : "json";
  if (field.kind === "strings") return Array.isArray(value) && value.every((item) => typeof item !== "object") ? "strings" : "json";
  return typeof value === "object" ? "json" : field.kind;
}

/** Whether a nested message or list has anything in it to draw. */
export function isEmptyValue(value: unknown): boolean {
  if (value === undefined || value === null || value === "") return true;
  return typeof value === "object" && Object.keys(value).length === 0;
}

/** What to call a row in a heading: its name, slug, email, code, number or id. */
export function rowTitle(row: unknown, fields: readonly ResultField[]): string {
  for (const field of fields) {
    if (field.redacted || !(NAMES.includes(field.name) || field.kind === "id")) continue;
    if (field.name === "id") continue;
    const value = valueOf(row, field);
    if (typeof value === "string" && value) return value;
  }
  const id = fields.find((field) => field.name === "id" && !field.redacted);
  const value = id && valueOf(row, id);
  return value === undefined || value === null ? "" : String(value);
}

// ── A value as text ─────────────────────────────────────────────────────────

export interface Shown {
  text: string;
  /** Nothing to show: drawn muted. */
  empty?: boolean;
  mono?: boolean;
  /** The whole value when `text` is shorter than it. */
  title?: string;
  /** What a sort compares; null sorts last either way. */
  sort: string | number | null;
}

const EMPTY: Shown = { text: "—", empty: true, sort: null };

/** JSON text for anything, whatever its depth. */
export function jsonText(value: unknown, indent?: number): string {
  try {
    return JSON.stringify(value, null, indent) ?? "";
  } catch {
    return "(nested too deeply to show)";
  }
}

/** The common prefix of an enum's values (`ORDER_STATUS_`), which its label already says. */
export function enumPrefix(schema: JsonSchema): string {
  const values = (schema.enum ?? []).filter((v): v is string => typeof v === "string");
  if (values.length < 2) return "";
  let prefix = values[0];
  for (const value of values) while (!value.startsWith(prefix)) prefix = prefix.slice(0, -1);
  return prefix.slice(0, prefix.lastIndexOf("_") + 1);
}

const isNumeric = (value: unknown): value is string | number => (typeof value === "number" && Number.isFinite(value)) || (typeof value === "string" && /^-?\d+(\.\d+)?$/.test(value));

function numberText(value: string | number): string {
  // An int64 past 2^53 keeps its digits.
  if (typeof value === "string" && /^-?\d+$/.test(value)) return BigInt(value).toLocaleString("en-US");
  return Number(value).toLocaleString("en-US", { maximumFractionDigits: 6 });
}

/**
 * Cents as an amount. The currency is the message's own `currency` field:
 * without one the amount has no symbol, because the schema does not say
 * which currency it is.
 */
function moneyText(value: string | number, currency: unknown): string {
  const amount = Number(value) / 100;
  if (typeof currency === "string" && /^[A-Za-z]{3}$/.test(currency)) {
    try {
      return new Intl.NumberFormat("en-US", { style: "currency", currency: currency.toUpperCase(), minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(amount);
    } catch {
      // Not a code this browser knows: the plain amount.
    }
  }
  return amount.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
}

function dateText(at: Date, long: boolean): string {
  if (long) return at.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
  const sameYear = at.getFullYear() === new Date().getFullYear();
  return at.toLocaleDateString(undefined, { month: "short", day: "numeric", ...(sameYear ? {} : { year: "numeric" }) });
}

/** One value as the view draws it. `row` is the message it sits in; `long` gives a date its time. */
export function show(field: ResultField, value: unknown, { row, long = false }: { row?: unknown; long?: boolean } = {}): Shown {
  if ((value === undefined || value === null) && field.nullable) return EMPTY;
  const plain = (text: string): Shown => (text ? { text, title: text, sort: text.toLowerCase() } : EMPTY);
  switch (kindFor(field, value)) {
    case "bool":
      if (value !== undefined && value !== null && typeof value !== "boolean") return plain(String(value));
      return { text: value ? "Yes" : "No", sort: value ? 1 : 0 };
    case "number":
    case "money": {
      const n = value ?? 0;
      // "NaN" and "Infinity" are protojson's own spellings.
      if (!isNumeric(n)) return plain(String(n));
      return field.kind === "money"
        ? { text: moneyText(n, isRow(row) ? valueOf(row, { key: "currency", name: "currency" }) : undefined), sort: Number(n) }
        : { text: numberText(n), sort: Number(n) };
    }
    case "datetime": {
      if (!value) return EMPTY;
      const at = new Date(String(value));
      if (Number.isNaN(at.getTime())) return plain(String(value));
      return { text: dateText(at, long), title: `${dateText(at, true)} (${String(value)})`, sort: at.getTime() };
    }
    case "enum": {
      const raw = String(value ?? "");
      const prefix = enumPrefix(field.schema);
      const short = prefix && raw.startsWith(prefix) ? raw.slice(prefix.length) : raw;
      if (!short || short === "UNSPECIFIED") return EMPTY;
      const words = /^[A-Z0-9_]+$/.test(short) ? short.toLowerCase().replace(/_/g, " ") : short;
      return { text: words[0].toUpperCase() + words.slice(1), title: raw, sort: words };
    }
    case "strings":
      return plain((Array.isArray(value) ? value : []).map(String).join(", "));
    case "list": {
      const count = Array.isArray(value) ? value.length : 0;
      return { text: count.toLocaleString("en-US"), sort: count };
    }
    case "message":
    case "json":
      return isEmptyValue(value) ? EMPTY : plain(typeof value === "object" ? jsonText(value) : String(value));
    case "id":
      return { ...plain(String(value ?? "")), mono: true };
    default:
      return plain(String(value ?? ""));
  }
}

/** Orders two cells; an empty one is last in either direction. */
export function compareShown(a: Shown, b: Shown, direction: "asc" | "desc"): number {
  if (a.sort === null || b.sort === null) return a.sort === b.sort ? 0 : a.sort === null ? 1 : -1;
  const order = typeof a.sort === "number" && typeof b.sort === "number" ? a.sort - b.sort : String(a.sort).localeCompare(String(b.sort), undefined, { numeric: true });
  return direction === "asc" ? order : -order;
}

/** A list's columns: every field but a nested message, which has its own section. A nested list is its count. */
export function columnsOf(fields: readonly ResultField[]): ResultField[] {
  return fields.filter((field) => field.kind !== "message");
}
