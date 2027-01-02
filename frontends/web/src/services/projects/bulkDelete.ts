// Copyright (c) 2026 Reliant Labs

/**
 * BULK DELETE on the Projects page: which selected rows can be deleted, the
 * confirmation the dialog asks for, the bounded fan-out, and the per-item
 * results in words. Pure: no React, no RPCs.
 *
 *   a project row   your own project: DeleteProject schedules it, restorable
 *                   for 7 days (Recently deleted on the Projects page, or
 *                   `reliant project restore`). A project shared
 *                   with you is its owner's to delete (an org admin's only
 *                   once the owner left the org, which the list cannot tell),
 *                   so it can be hidden in bulk but not deleted.
 *   an app-only row a control-plane hosted app: ScheduleAppDeletion stops it
 *                   now and purges it after 7 days. Owner or admin only,
 *                   confirmed with an emailed code. Several apps share ONE
 *                   code: the batch step-up (control-plane BeginAppsStepUp /
 *                   CompleteAppsStepUp) grants the person exactly the listed
 *                   apps, each deletion (ScheduleAppDeletion.batch_id) using
 *                   it once. A control plane without it answers Unimplemented,
 *                   and the apps fall back to a code each, one after another
 *                   (the app step-up, control-plane internal/appstepup). A
 *                   protected environment needs its own step-up either way,
 *                   on its Secrets page; such an app is reported as failed
 *                   with that reason, never skipped silently.
 */

import { ConnectError } from "@connectrpc/connect";

import { SAMPLE_APP } from "@/components/Forge/Sample/sampleApp";
import type { OrgAuthority } from "@/components/Forge/orgAuthority";
import { hasErrorReason } from "@/lib/errorReasons";
import { APP_DELETION_GRACE_DAYS, DELETE_APP_NEEDS_ADMIN, appDeletionRefusalOf, type AppDeletionRefusal } from "@/services/forge/appDeletion";

import { appRowKey, type CatalogRow, type ListedRow } from "./catalog";
import { PROJECT_RESTORE_DAYS } from "./restore";

export { PROJECT_RESTORE_DAYS };

/** DeleteProject calls in flight at once. */
export const PROJECT_DELETE_CONCURRENCY = 4;

/** ScheduleAppDeletion calls in flight at once, under one batch step-up. */
export const APP_DELETE_CONCURRENCY = 4;

/** The most apps one batch step-up may list (control-plane appbatchstepup.MaxApps). */
export const APP_BATCH_MAX = 100;

export const SHARED_PROJECT_NOT_DELETABLE = "Shared with you: only its owner can delete it.";
export const SAMPLE_APP_NOT_DELETABLE = "The tour's sample app can't be deleted.";

/** One row the batch deletes: a project (by id) or an app-only row's app (by name). */
export interface BulkTarget {
  /** The row's key: a project id, or `app:<name>`. */
  key: string;
  name: string;
  kind: "project" | "app";
  /** The project id, or the app's name (ScheduleAppDeletion's `project`). */
  id: string;
}

/** Whether `row` can be deleted by this person, and why not. */
export function deleteBlockOf(row: CatalogRow, authority: OrgAuthority): string | null {
  if (row.kind === "project") return row.shared ? SHARED_PROJECT_NOT_DELETABLE : null;
  if (row.key === appRowKey(SAMPLE_APP)) return SAMPLE_APP_NOT_DELETABLE;
  // "unknown" stays enabled: the server decides, and its refusal is shown per app.
  return authority === "member" ? DELETE_APP_NEEDS_ADMIN : null;
}

export function bulkTargetOf(row: CatalogRow): BulkTarget {
  return row.kind === "project"
    ? { key: row.key, name: row.name, kind: "project", id: row.project.id }
    : { key: row.key, name: row.name, kind: "app", id: row.app.name };
}

export interface BulkSelection {
  /** The selected rows the person can delete, projects first, in list order. */
  deletable: BulkTarget[];
  /** The selected rows they cannot, each with why. */
  blocked: { entry: ListedRow; reason: string }[];
}

/** Split the selected rows into what Delete acts on and what it leaves. */
export function bulkSelectionOf(selected: readonly ListedRow[], authority: OrgAuthority): BulkSelection {
  const deletable: BulkTarget[] = [];
  const blocked: BulkSelection["blocked"] = [];
  for (const entry of selected) {
    const reason = deleteBlockOf(entry.row, authority);
    if (reason) blocked.push({ entry, reason });
    else deletable.push(bulkTargetOf(entry.row));
  }
  deletable.sort((a, b) => (a.kind === b.kind ? 0 : a.kind === "project" ? -1 : 1));
  return { deletable, blocked };
}

/** The confirmation: the number of rows being deleted, or the word "delete". */
export function confirmationAccepted(typed: string, count: number): boolean {
  const text = typed.trim().toLowerCase();
  return count > 0 && (text === String(count) || text === "delete");
}

/**
 * Run `fn` over `items`, at most `limit` at a time. Never rejects: each
 * item's failure is `fn`'s to record.
 */
export async function forEachBounded<T>(items: readonly T[], limit: number, fn: (item: T) => Promise<void>): Promise<void> {
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const item = items[next++];
      try {
        await fn(item);
      } catch {
        // fn records its own failure; one item never stops the rest.
      }
    }
  };
  await Promise.all(Array.from({ length: Math.min(Math.max(1, limit), items.length) }, worker));
}

export type BulkOutcome =
  | { status: "pending" }
  | { status: "running" }
  | { status: "deleted" }
  | { status: "failed"; reason: string }
  /** Not attempted: the person skipped its code, or stopped the batch. */
  | { status: "skipped"; reason: string };

/** A failed request's reason, in the server's words where it gave some. */
export function failureReason(err: unknown): string {
  if (err instanceof ConnectError) return err.rawMessage || "The request failed.";
  if (err instanceof Error && err.message) return err.message;
  return "The request failed.";
}

/** Why an app's delete was refused once its code was confirmed (AppDeletionRefusal), as one line. */
export function appRefusalReason(refusal: AppDeletionRefusal): string {
  switch (refusal.kind) {
    case "environment-step-up":
      return "It has protected environments: confirm each on its Secrets page, then retry.";
    case "app-step-up":
      return "The confirmation ran out before the delete; retry for a new code.";
    case "message":
      return refusal.text;
  }
}

/**
 * Why a deletion under a batch step-up was refused, as one line. The batch
 * not covering the app (expired, used, not listed) and a protected
 * environment's own step-up are told apart by their reasons.
 */
export function batchDeleteReason(err: unknown): string {
  if (hasErrorReason(err, "app_batch_step_up_required")) {
    return "The confirmation no longer covers it (it expired or was used); retry for a new code.";
  }
  // The batch grant was live, so a step_up_required is a protected environment's.
  return appRefusalReason(appDeletionRefusalOf(err, true));
}

/** Why a whole batch was refused before any code went out (an app not the org's, not an admin), as one line. */
export function batchBeginReason(err: unknown): string {
  return appRefusalReason(appDeletionRefusalOf(err, false));
}

/** The apps in groups a batch step-up can take, in order. */
export function batchesOf<T>(items: readonly T[], size = APP_BATCH_MAX): T[][] {
  const out: T[][] = [];
  for (let i = 0; i < items.length; i += size) out.push(items.slice(i, i + size));
  return out;
}

export interface BulkTally {
  deleted: number;
  failed: number;
  skipped: number;
  /** Not finished yet (pending or running). */
  open: number;
}

export function bulkTally(targets: readonly BulkTarget[], outcomes: Readonly<Record<string, BulkOutcome>>): BulkTally {
  const tally: BulkTally = { deleted: 0, failed: 0, skipped: 0, open: 0 };
  for (const t of targets) {
    const o = outcomes[t.key];
    if (!o || o.status === "pending" || o.status === "running") tally.open += 1;
    else tally[o.status] += 1;
  }
  return tally;
}

/**
 * The batch in one line: "52 deleted, 1 failed: <reason>". One failure names
 * its reason; several are listed per item beside it.
 */
export function bulkSummary(targets: readonly BulkTarget[], outcomes: Readonly<Record<string, BulkOutcome>>): string {
  const tally = bulkTally(targets, outcomes);
  const parts = [`${tally.deleted} deleted`];
  if (tally.failed > 0) {
    const failed = targets.map((t) => outcomes[t.key]).filter((o): o is Extract<BulkOutcome, { status: "failed" }> => o?.status === "failed");
    parts.push(tally.failed === 1 ? `1 failed: ${failed[0].reason}` : `${tally.failed} failed`);
  }
  if (tally.skipped > 0) parts.push(`${tally.skipped} skipped`);
  if (tally.open > 0) parts.push(`${tally.open} in progress`);
  return parts.join(", ");
}

/** The targets to run again: every one that failed or was skipped. */
export function retryTargets(targets: readonly BulkTarget[], outcomes: Readonly<Record<string, BulkOutcome>>): BulkTarget[] {
  return targets.filter((t) => {
    const s = outcomes[t.key]?.status;
    return s === "failed" || s === "skipped";
  });
}

/** What the confirmation says happens, per kind. */
export function restoreNote(projects: number, apps: number): string[] {
  const lines: string[] = [];
  if (projects > 0) {
    lines.push(
      `${projects === 1 ? "The project and its" : "The projects and their"} chats and automations leave every list now, and are deleted for good after ${PROJECT_RESTORE_DAYS} days. Until then, restore ${projects === 1 ? "it" : "one"} from Recently deleted on the Projects page. Nothing on your machines is deleted.`,
    );
  }
  if (apps > 0) {
    lines.push(
      `${apps === 1 ? "The app stops" : "The apps stop"} now and ${apps === 1 ? "is" : "are"} purged after ${APP_DELETION_GRACE_DAYS} days, with ${apps === 1 ? "its" : "their"} environments, data, domains and secrets. ${apps === 1 ? "If it has sign-in, its" : "If they have sign-in, their"} users' accounts go too. Until then, cancel from the app's page.`,
    );
  }
  return lines;
}
