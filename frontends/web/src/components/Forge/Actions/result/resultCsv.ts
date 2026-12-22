// Copyright (c) 2026 Reliant Labs

/**
 * A result table as CSV: every column, shown or not, of every row loaded.
 *
 * Raw values, not the view's words: cents, RFC 3339 instants and enum names,
 * so a script reads them. A redacted field stays "Redacted": an empty cell
 * would read as a value that was never set.
 *
 * Formula injection. The values are the app's customers' (a name, a note),
 * and a spreadsheet runs a cell that begins with `=`, `+`, `-` or `@`. Such
 * text is prefixed with an apostrophe, which spreadsheets read as "this is
 * text". A real number keeps its minus sign.
 */

import { jsonText, kindFor, valueOf, type ResultField } from "./responseShape";

const NUMBER = /^-?\d+(\.\d+)?([eE][+-]?\d+)?$/;
/** A formula's first character, past anything a spreadsheet skips to reach it. */
const FORMULA = /^[\s\p{Cc}]*[=+\-@\uff1d\uff0b\uff0d\uff20]/u;

export function csvText(text: string): string {
  const safe = FORMULA.test(text) ? `'${text}` : text;
  return /[",\r\n]/.test(safe) ? `"${safe.replace(/"/g, '""')}"` : safe;
}

function csvCell(field: ResultField, row: unknown): string {
  if (field.redacted) return "Redacted";
  const value = valueOf(row, field);
  switch (kindFor(field, value)) {
    case "number":
    case "money": {
      const text = String(value ?? (field.nullable ? "" : 0));
      return NUMBER.test(text) ? text : csvText(text);
    }
    case "bool":
      return value === undefined || value === null ? (field.nullable ? "" : "false") : csvText(String(value));
    case "list":
      return String(Array.isArray(value) ? value.length : 0);
    default:
      if (value === undefined || value === null) return "";
      return csvText(typeof value === "object" ? jsonText(value) : String(value));
  }
}

/** The header is the proto field names; a nested list's column is its row count. */
export function resultCsv(columns: readonly ResultField[], rows: readonly unknown[]): string {
  return [columns.map((c) => csvText(c.name)), ...rows.map((row) => columns.map((c) => csvCell(c, row)))].map((line) => line.join(",")).join("\r\n");
}

export function downloadCsv(filename: string, csv: string): void {
  const url = URL.createObjectURL(new Blob([csv], { type: "text/csv;charset=utf-8" }));
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = filename;
  anchor.click();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}
