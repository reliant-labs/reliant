import { readFileSync } from "node:fs";
import { pathToFileURL } from "node:url";

export function reconcile(rows, limits = false) {
  if (!Array.isArray(rows) || rows.length === 0) throw new Error("no voice session samples");
  let paid = false;
  let drained = false;
  for (const s of rows) {
    const fail = (why) => { throw new Error(`${s.id}: ${why}`); };
    if (!s.ended_at || !s.end_reason) fail("session not finalized");
    const nanos = (key) => {
      if (typeof s[key] !== "string" || !/^\d+$/.test(s[key])) fail(`missing or invalid ${key}`);
      return BigInt(s[key]);
    };
    const expected = nanos("expected"), billed = nanos("billed"), charged = nanos("charged");
    if (billed !== expected) fail("billed differs from expected");
    if (charged > billed) fail("overcharged");
    if (typeof s.waived !== "boolean") fail("missing waiver status");
    if (s.waived ? charged !== 0n : (!limits || s.end_reason !== "credit_exhausted") && charged !== billed) fail("incorrect collected amount");
    if (billed > 0n && (!Number.isInteger(s.charges) || s.charges < 1)) fail("missing charge samples");
    if (s.ledger == null) {
      if (charged > 0n) fail("missing ledger sample");
    } else if (nanos("ledger") !== charged) fail("ledger differs from collected amount");
    paid ||= !s.waived && charged > 0n;
    drained ||= !s.waived && s.end_reason === "credit_exhausted" && billed > charged;
  }
  if (!paid) throw new Error("no paid speech samples");
  if (limits && !drained) throw new Error("no partially funded budget-cutoff sample");
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    const rows = JSON.parse(readFileSync(0, "utf8"));
    reconcile(rows, process.argv[2] === "--limits");
    console.log(`reconciled ${rows.length} voice sessions`);
  } catch (error) {
    console.error(`voice-e2e: ${error.message}`);
    process.exitCode = 1;
  }
}
