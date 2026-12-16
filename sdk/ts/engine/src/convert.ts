// Wire types to the plain values the SDK hands out: Dates for timestamps, JSON
// for google.protobuf.Struct and Value, numbers for counts.

import { create, fromJson, type JsonObject, type JsonValue } from "@bufbuild/protobuf";
import {
  DurationSchema,
  ValueSchema,
  timestampDate,
  type Duration,
  type Timestamp,
  type Value,
} from "@bufbuild/protobuf/wkt";

export type { JsonObject, JsonValue };

export function toDate(ts: Timestamp | undefined): Date | undefined {
  return ts ? timestampDate(ts) : undefined;
}

export function jsonToValues(inputs: Record<string, JsonValue> | undefined): Record<string, Value> {
  const out: Record<string, Value> = {};
  for (const [k, v] of Object.entries(inputs ?? {})) out[k] = fromJson(ValueSchema, v);
  return out;
}

/** A duration given in milliseconds, as a google.protobuf.Duration. */
export function msToDuration(ms: number | undefined): Duration | undefined {
  if (ms === undefined) return undefined;
  const whole = Math.floor(ms / 1000);
  return create(DurationSchema, { seconds: BigInt(whole), nanos: Math.round((ms - whole * 1000) * 1e6) });
}

/** A field the server sends as int64: a count or a seq, well inside 2^53. */
export function int64ToNumber(v: bigint): number {
  return Number(v);
}
