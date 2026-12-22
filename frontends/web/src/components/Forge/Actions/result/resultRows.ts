// Copyright (c) 2026 Reliant Labs

/**
 * A result's list as rows of a subject, free of React: which lists are
 * (forge marks one declaring `(forge.v1.admin_field).row_subject`), and one
 * item as the row an action of that subject is prefilled from.
 */

import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsTypes";

import { fieldKey } from "../adminActionForm";
import { valueOf, type ResultField } from "./responseShape";

/** The JSON Schema annotation forge stamps on a response list whose items are rows of a subject, naming it. */
export const ROW_SUBJECT_ANNOTATION = "x-forge-row-subject";

/** The subject the list's items are rows of, "" for none. */
export function rowSubjectOf(field: Pick<ResultField, "kind" | "schema">): string {
  const subject = (field.schema as Record<string, unknown>)[ROW_SUBJECT_ANNOTATION];
  return field.kind === "list" && typeof subject === "string" ? subject : "";
}

/**
 * An item as the subject row `action` is prefilled from: each column its
 * `from_row` names, read from the item's field of that name.
 *
 * A column the item doesn't give stays undefined, and the action refuses to
 * run on it by name (missingRowColumns) rather than run on a guess. A
 * redacted field is one. An absent figure or flag is not: protojson leaves
 * out a field at its default, so it is 0 or false. An absent id or text is
 * the empty string, which names no row.
 */
export function itemRow(action: Pick<AdminActionView, "fromRow">, fields: readonly ResultField[], item: unknown): Record<string, unknown> {
  const row: Record<string, unknown> = {};
  for (const column of Object.values(action.fromRow)) {
    const field = fields.find((candidate) => fieldKey(candidate.name) === fieldKey(column));
    if (!field || field.redacted) continue;
    const value = valueOf(item, field);
    if (value !== undefined && value !== null) row[column] = value === "" ? undefined : value;
    else if (!field.nullable && (field.kind === "number" || field.kind === "money")) row[column] = 0;
    else if (!field.nullable && field.kind === "bool") row[column] = false;
  }
  return row;
}
