// Copyright (c) 2026 Reliant Labs

/**
 * RESTORING A HOSTED DATABASE, as its owner asks for it (design-db-safety
 * §1.2, §2; R-2): what the restore dialog sends and what the "Restored
 * copies" list says. Pure, so every rule the UI applies before the server
 * does is tested here.
 *
 * A restore never touches the database the app uses (owner decision D1,
 * "separate restored copy"). DeployService.RestoreManagedDatabase creates a
 * RESTORED COPY: a new database beside the declared ones, bootstrapped from
 * a backup of the source at a point in time. The app keeps using the source.
 * The copy becomes part of the app only when main.k declares a
 * forge.ManagedDatabase of its name (`forge db restore <env> --adopt
 * <name>`, or the adopt snippet pasted by hand); otherwise it is discarded,
 * or expires 14 days after it became ready (Keep 14 more days, up to 60 days
 * after it was asked for).
 *
 * The server is the authority on every rule here (the window, the name, the
 * lifetime); this module only keeps the dialog from sending a request the
 * server would refuse, and words what it answers.
 */

import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import { DatabaseRestoreState, type DatabaseRestore } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import type { StatusTone } from "@/components/forge-ui/status";
import { formatAbsoluteTime } from "@/lib/relativeTime";

import type { BackupRow, BackupsView, RestoreWindow } from "./backupsModel";

const MINUTE_MS = 60 * 1000;
const HOUR_MS = 60 * MINUTE_MS;
const DAY_MS = 24 * HOUR_MS;

/** The archive timeout: the newest writes may be this far from reaching the backup store. */
export const ARCHIVE_LAG_MS = 5 * MINUTE_MS;

// ── The new database's name ─────────────────────────────────────────────────

/** forge's database name rule (pkg/deploy/v1alpha1 ValidateDatabaseName): an RFC-1123 label of at most 40. */
export const DATABASE_NAME_MAX = 40;
const DATABASE_NAME_RE = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/;

const pad = (n: number, width = 2) => String(n).padStart(width, "0");

/**
 * The name the server would choose, "<source>-restore-<yyyymmddhhmm>" (UTC),
 * shortened at the source's end so it fits the 40 characters a name may have.
 */
export function defaultRestoreName(source: string, at: number): string {
  const d = new Date(at);
  const stamp = `${d.getUTCFullYear()}${pad(d.getUTCMonth() + 1)}${pad(d.getUTCDate())}${pad(d.getUTCHours())}${pad(d.getUTCMinutes())}`;
  const suffix = `-restore-${stamp}`;
  const head = source.slice(0, DATABASE_NAME_MAX - suffix.length).replace(/-+$/, "");
  return `${head || "db"}${suffix}`;
}

/** Why `name` cannot be the new database's name, or null when it can. `taken`: the environment's databases and active restores. */
export function targetNameProblem(name: string, taken: ReadonlySet<string>): string | null {
  if (name === "") return "Name the new database.";
  if (name.length > DATABASE_NAME_MAX) return `A database name is at most ${DATABASE_NAME_MAX} characters.`;
  if (!DATABASE_NAME_RE.test(name)) return "Use lowercase letters, digits and dashes, starting and ending with a letter or digit.";
  if (taken.has(name)) return `${name} is already a database in this environment.`;
  return null;
}

// ── The point to restore to ─────────────────────────────────────────────────

/** Where the restore goes: the newest archived write, a moment the user picks, or a base backup's moment. */
export type RestorePoint = { kind: "latest" } | { kind: "time"; at: number } | { kind: "backup"; at: number };

/** The newest moment a restore reaches right now: now while archiving is healthy, else the last backup. */
function windowEnd(window: RestoreWindow, now: number): number {
  return window.latestIsNow ? now : Date.parse(window.latest);
}

/**
 * Why a picked moment cannot be restored to, or null when it can. With no
 * window reported (an older control plane), only "latest" and a listed
 * backup are offered, so a picked time is refused here rather than by the
 * server.
 */
export function pointProblem(point: RestorePoint, window: RestoreWindow | null, now: number): string | null {
  if (point.kind === "latest") return null;
  if (!Number.isFinite(point.at)) return "Pick a date and time.";
  if (!window) return point.kind === "backup" ? null : "The restorable window is not reported, so pick the latest point or a backup.";
  const earliest = Date.parse(window.earliest);
  if (point.at < earliest) return `That is before the oldest moment you can restore to, ${formatAbsoluteTime(window.earliest)}.`;
  if (point.at > now) return "That is in the future.";
  if (point.at > windowEnd(window, now)) return `That is after the last backup, ${formatAbsoluteTime(window.latest)}: nothing written since can be recovered until archiving works again.`;
  return null;
}

/** True when the moment is so recent its writes may not be archived yet (the restore then stops at the newest archived write). */
export function pointIsRecent(point: RestorePoint, now: number): boolean {
  return point.kind === "latest" || now - point.at < ARCHIVE_LAG_MS;
}

/** The base backups a restore can go to: completed, inside the window when one is reported. Newest first. */
export function restorableBackups(rows: readonly BackupRow[], window: RestoreWindow | null): BackupRow[] {
  const earliest = window ? Date.parse(window.earliest) : -Infinity;
  return rows.filter((row) => row.status === "completed" && Date.parse(row.at) >= earliest);
}

/** epoch ms → a `<input type="datetime-local">` value, in the browser's time zone, to the minute. */
export function toLocalInputValue(ms: number): string {
  const d = new Date(ms);
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;
}

/** A `<input type="datetime-local">` value (the browser's time zone) → epoch ms; NaN when empty or malformed. */
export function fromLocalInputValue(value: string): number {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2}))?$/.exec(value);
  if (!m) return NaN;
  const [, y, mo, d, h, mi, s] = m;
  return new Date(Number(y), Number(mo) - 1, Number(d), Number(h), Number(mi), Number(s ?? 0)).getTime();
}

/**
 * The moment a datetime-local value names. The picker is to the minute, so
 * the minute the window starts in means the window's first moment, not a
 * refusal for being seconds early.
 */
export function pickedMoment(value: string, window: RestoreWindow | null): number {
  const at = fromLocalInputValue(value);
  if (!window || !Number.isFinite(at)) return at;
  const earliest = Date.parse(window.earliest);
  return at < earliest && earliest - at < MINUTE_MS ? earliest : at;
}

/** The browser's time zone, for the sentence under the picker ("Times are in Europe/Berlin"). */
export function localTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "your local time";
  } catch {
    return "your local time";
  }
}

// ── The restored copies ─────────────────────────────────────────────────────

export type RestoreStateKey = "requested" | "restoring" | "ready" | "failed" | "adopted" | "discarded" | "expired" | "unknown";

const STATE_KEYS: Record<DatabaseRestoreState, RestoreStateKey> = {
  [DatabaseRestoreState.UNSPECIFIED]: "unknown",
  [DatabaseRestoreState.REQUESTED]: "requested",
  [DatabaseRestoreState.RESTORING]: "restoring",
  [DatabaseRestoreState.READY]: "ready",
  [DatabaseRestoreState.FAILED]: "failed",
  [DatabaseRestoreState.ADOPTED]: "adopted",
  [DatabaseRestoreState.DISCARDED]: "discarded",
  [DatabaseRestoreState.EXPIRED]: "expired",
};

export const RESTORE_STATE: Record<RestoreStateKey, { label: string; tone: StatusTone; busy: boolean }> = {
  requested: { label: "Requested", tone: "neutral", busy: true },
  restoring: { label: "Restoring", tone: "neutral", busy: true },
  ready: { label: "Ready", tone: "success", busy: false },
  failed: { label: "Failed", tone: "danger", busy: false },
  adopted: { label: "Adopted", tone: "neutral", busy: false },
  discarded: { label: "Discarded", tone: "neutral", busy: false },
  expired: { label: "Expired", tone: "neutral", busy: false },
  unknown: { label: "Unknown", tone: "neutral", busy: false },
};

/** The states a copy is listed in: it exists (or is coming), and is not part of the app yet. */
const LISTED: ReadonlySet<RestoreStateKey> = new Set(["requested", "restoring", "ready", "failed"]);
/** The states whose copy holds its name (a new restore cannot reuse it). */
const HOLDS_NAME: ReadonlySet<RestoreStateKey> = new Set(["requested", "restoring", "ready", "failed"]);

export interface RestoredCopy {
  id: string;
  /** The restored database's name. */
  name: string;
  source: string;
  state: RestoreStateKey;
  /** RFC3339 restored to; null = the latest archived point. */
  restoredTo: string | null;
  /** RFC3339 asked for. */
  createdAt: string | null;
  /** RFC3339 it is discarded at unless adopted or kept longer; null until it is ready. */
  expiresAt: string | null;
  failureReason: string;
  /** The forge.ManagedDatabase declaration that adopts it (KCL); "" once inactive. */
  adoptSnippet: string;
  /** Keep 14 more days: allowed, or why not. */
  extend: { allowed: true } | { allowed: false; reason: string };
  /** Discard: allowed for any copy that is not part of the app. */
  canDiscard: boolean;
}

function iso(ts: Timestamp | undefined): string | null {
  return ts ? timestampDate(ts).toISOString() : null;
}

/** One DatabaseRestore → what its row says. */
export function restoredCopy(r: DatabaseRestore): RestoredCopy {
  const state = STATE_KEYS[r.state] ?? "unknown";
  const expiresAt = iso(r.expiresAt);
  const latest = iso(r.latestExpiresAt);
  let extend: RestoredCopy["extend"];
  if (state !== "ready") extend = { allowed: false, reason: "Only a ready copy can be kept longer." };
  // A minute's slack: an extension that would add nothing is not offered.
  else if (expiresAt && latest && Date.parse(expiresAt) >= Date.parse(latest) - MINUTE_MS)
    extend = { allowed: false, reason: `Kept as long as it can be: 60 days after it was asked for, ${formatAbsoluteTime(latest)}.` };
  else extend = { allowed: true };
  return {
    id: r.id,
    name: r.targetDatabase,
    source: r.sourceDatabase,
    state,
    restoredTo: iso(r.pointInTime),
    createdAt: iso(r.createdAt),
    expiresAt,
    failureReason: r.failureReason,
    adoptSnippet: r.adoptSnippet,
    extend,
    canDiscard: LISTED.has(state),
  };
}

/** The copies restored from `source` that are listed under its card, newest first. */
export function restoredCopiesOf(restores: readonly DatabaseRestore[], source: string): RestoredCopy[] {
  return restores
    .filter((r) => r.sourceDatabase === source)
    .map(restoredCopy)
    .filter((copy) => LISTED.has(copy.state))
    .sort((a, b) => Date.parse(b.createdAt ?? "") - Date.parse(a.createdAt ?? "") || a.name.localeCompare(b.name));
}

/** The names the environment's restores hold: a new restore's name must not be one of them. */
export function namesHeldByRestores(restores: readonly DatabaseRestore[]): string[] {
  return restores.filter((r) => HOLDS_NAME.has(STATE_KEYS[r.state] ?? "unknown")).map((r) => r.targetDatabase);
}

/** "in 13 days", "in 5 hours", "within the hour"; null when there is no expiry. */
export function expiresInText(expiresAt: string | null, now: number): string | null {
  if (!expiresAt) return null;
  const left = Date.parse(expiresAt) - now;
  if (left <= HOUR_MS) return "within the hour";
  if (left < DAY_MS) {
    const hours = Math.floor(left / HOUR_MS);
    return `in ${hours} ${hours === 1 ? "hour" : "hours"}`;
  }
  const days = Math.floor(left / DAY_MS);
  return `in ${days} ${days === 1 ? "day" : "days"}`;
}

/**
 * The forge command that makes the copy part of the app: it writes the
 * adopt declaration into the environment's main.k; with `repoint`, it also
 * points every reference to the source at the copy (the app switches to it on
 * the next deploy). Either way it is an edit the user reviews and deploys.
 */
export function adoptCommand(env: string, name: string, repoint: boolean): string {
  return `forge db restore ${env} --adopt ${name}${repoint ? " --repoint" : ""}`;
}

// ── The Restore button ──────────────────────────────────────────────────────

/** Restored copies in these states count toward an environment's limit (control-plane too_many_restores). */
const COUNTED: ReadonlySet<RestoreStateKey> = new Set(["requested", "restoring", "ready"]);
export const MAX_ACTIVE_RESTORES = 3;

/** How many restored copies of the environment count toward its limit. */
export function activeRestoreCount(restores: readonly DatabaseRestore[]): number {
  return restores.filter((r) => COUNTED.has(STATE_KEYS[r.state] ?? "unknown")).length;
}

export const RESTORE_NEEDS_ADMIN = "Restoring a database needs an org owner or admin.";
export const RESTORED_COPY_NEEDS_ADMIN = "Keeping or discarding a restored copy needs an org owner or admin.";

export type RestoreAvailability = { show: false } | { show: true; disabledReason: string | null };

/**
 * Whether the card offers Restore, and if it is off, why. `active` is the
 * environment's count of restored copies, null when the control plane has no
 * restores (the button is not shown). A courtesy: the server decides, so an
 * unknown role leaves it on (orgAuthority.ts).
 */
export function restoreAvailability(
  view: Pick<BackupsView, "restored" | "lastCompleted">,
  authority: "admin" | "member" | "unknown",
  active: number | null,
): RestoreAvailability {
  // A restored copy cannot be the source of a restore (v1): restore its source.
  if (active === null || view.restored) return { show: false };
  if (authority === "member") return { show: true, disabledReason: RESTORE_NEEDS_ADMIN };
  if (!view.lastCompleted) return { show: true, disabledReason: "No backup has completed yet, so there is nothing to restore to." };
  if (active >= MAX_ACTIVE_RESTORES) {
    return { show: true, disabledReason: `This environment already has ${MAX_ACTIVE_RESTORES} restored copies. Discard one to restore again.` };
  }
  return { show: true, disabledReason: null };
}
