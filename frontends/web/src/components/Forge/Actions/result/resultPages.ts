// Copyright (c) 2026 Reliant Labs

/**
 * Loading more of a paged result, free of React: whether an action pages, the
 * request for the next page, and the pages as one response.
 *
 * A page is another run of the action, authorized and audited like the first,
 * so only a read pages: running a mutation again to see more of its answer
 * would do it again. The paging fields are the AIP-158 pair the control plane
 * and forge's own list rpcs use, `page_token` and `next_page_token`.
 */

import { resolveLocalSchema, schemaProperties, type JsonSchema } from "@/lib/jsonSchema";
import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsTypes";

import { fieldKey } from "../adminActionForm";
import { isRow, type Row } from "./responseShape";

const REQUEST_TOKEN = fieldKey("page_token");
const RESPONSE_TOKEN = fieldKey("next_page_token");

/** The JSON key of the message's field `wanted` (a fieldKey), if it declares one. */
function propertyNamed(schema: JsonSchema | undefined, wanted: string): string | undefined {
  if (!schema) return undefined;
  return schemaProperties(resolveLocalSchema(schema)).find(([key]) => fieldKey(key) === wanted)?.[0];
}

export const isPagingField = (name: string) => fieldKey(name) === RESPONSE_TOKEN;

/** A read whose request takes a page token and whose response hands one back. One that waits for approval answers no page to add. */
export function canLoadMore(action: Pick<AdminActionView, "mutating" | "requiresApproval" | "requestSchema" | "responseSchema">): boolean {
  if (action.mutating || action.requiresApproval) return false;
  return !!propertyNamed(action.requestSchema, REQUEST_TOKEN) && !!propertyNamed(action.responseSchema, RESPONSE_TOKEN);
}

function tokenOf(page: unknown): string {
  if (!isRow(page)) return "";
  const key = Object.keys(page).find((candidate) => fieldKey(candidate) === RESPONSE_TOKEN);
  const token = key === undefined ? undefined : page[key];
  return typeof token === "string" ? token : "";
}

/** The next page's token, "" when there is none: the last page, or an app answering a token it already answered. */
export function nextPageToken(pages: readonly unknown[]): string {
  const tokens = pages.map(tokenOf);
  const last = tokens[tokens.length - 1] ?? "";
  return tokens.indexOf(last) < tokens.length - 1 ? "" : last;
}

/** The first run's request with the next page's token in it. */
export function nextPageRequest(action: Pick<AdminActionView, "requestSchema">, requestJson: string, token: string): string {
  const key = propertyNamed(action.requestSchema, REQUEST_TOKEN) ?? "page_token";
  const body: Row = {};
  for (const [name, value] of Object.entries(JSON.parse(requestJson) as Row)) if (fieldKey(name) !== REQUEST_TOKEN) body[name] = value;
  return JSON.stringify({ ...body, [key]: token });
}

/** Every page as one response: the first's fields, with each top-level list carrying every page's rows. */
export function mergePages(pages: readonly unknown[]): unknown {
  const [first, ...rest] = pages;
  if (rest.length === 0 || !isRow(first)) return first;
  const merged: Row = { ...first };
  for (const page of rest) {
    if (!isRow(page)) continue;
    for (const [key, value] of Object.entries(page)) {
      if (!Array.isArray(value)) continue;
      const before = merged[key];
      merged[key] = [...(Array.isArray(before) ? before : []), ...value];
    }
  }
  return merged;
}
