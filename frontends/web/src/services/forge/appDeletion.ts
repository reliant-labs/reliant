// Copyright (c) 2025 Reliant Labs

/**
 * DELETING A HOSTED APP: the control plane's scheduled deletion, in the UI's
 * terms (control-plane docs/design/unified-shell-and-projects.md §11.3,
 * "Delete an app"; DeployService ScheduleAppDeletion and friends).
 *
 * Pure: conversions and error classification, no React and no RPCs, so every
 * branch is a unit test. The dialogs (components/Forge/Overview/AppDeletion.tsx)
 * and the hooks (hooks/forge-app-deletion-queries.ts) read only these shapes.
 *
 * ── WHAT THE SERVER DOES, WHICH THE COPY MUST MATCH ─────────────────────────
 *
 *   now        every environment of the app stops (compute billing ends), and
 *              every deploy, promotion and new environment for it is refused
 *              (reason app_deletion_scheduled).
 *   +7 days    a worker purges it: every environment and its data, retained
 *              databases, release history and registry images, custom
 *              domains and certificates, and secrets; the app record goes,
 *              which frees the name.
 *   kept       activity, audit and spend history.
 *   cancel     clears the schedule and NOTHING else: the environments stay
 *              stopped until someone starts them. Refused once the purge has
 *              begun.
 *
 * ── WHO, AND WHAT PROVES IT ─────────────────────────────────────────────────
 *
 * An org owner or admin, signed in as a person, with a live step-up FOR THE
 * APP (BeginAppStepUp emails a code, CompleteAppStepUp redeems it) and, in
 * addition, a live step-up on every PROTECTED environment of the app
 * (SecretStoreService.BeginStepUp, the one the Secrets page asks for). A
 * missing one is FailedPrecondition with reason step_up_required, and the
 * server says which only in its message — which clients never branch on. The
 * dialog can still tell them apart, because it knows its own grant: a
 * step_up_required while the app grant it just obtained is live can only be a
 * protected environment's.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { AppDeletion as AppDeletionMessage, GetAppDeletionResponse } from "@/gen/controlplane/services/deploy/v1/deploy_pb";

import { cloudErrorDetail } from "./cloudEnvs";
import { isStepUpRequired } from "./secretStore";
import type { SendFailure, VerifyFailure } from "./stepUp";

/** The grace window between scheduling and the purge (control-plane deploy.AppDeletionGrace). */
export const APP_DELETION_GRACE_DAYS = 7;

/** A scheduled deletion. Times are ISO strings; absent when the server did not say. */
export interface AppDeletion {
  project: string;
  scheduledAt?: string;
  /** When the purge may begin: scheduledAt plus the grace window. */
  purgeAfter?: string;
  /** Set once the purge has begun; a cancel is refused after it. */
  purgeStartedAt?: string;
  /** The purge waits on a secret destroy an operator's kill switch holds. */
  secretDestroyPaused: boolean;
}

function toISO(ts: Timestamp | undefined): string | undefined {
  if (!ts) return undefined;
  try {
    const date = timestampDate(ts);
    if (!Number.isFinite(date.getTime()) || date.getTime() <= 0) return undefined;
    return date.toISOString();
  } catch {
    return undefined;
  }
}

export function appDeletionOf(msg: AppDeletionMessage): AppDeletion {
  const scheduledAt = toISO(msg.scheduledAt);
  const purgeAfter = toISO(msg.purgeAfter);
  const purgeStartedAt = toISO(msg.purgeStartedAt);
  return {
    project: msg.project,
    ...(scheduledAt ? { scheduledAt } : {}),
    ...(purgeAfter ? { purgeAfter } : {}),
    ...(purgeStartedAt ? { purgeStartedAt } : {}),
    secretDestroyPaused: msg.secretDestroyPaused,
  };
}

/** GetAppDeletion's answer: the scheduled deletion, or null when none is. */
export function appDeletionStateOf(res: GetAppDeletionResponse): AppDeletion | null {
  return res.deletion ? appDeletionOf(res.deletion) : null;
}

/**
 * How BeginAppStepUp failed, in the step-up reducer's vocabulary
 * (services/forge/stepUp.ts). Unimplemented is a control plane with no app
 * step-up configured: as dead an end as no mailer.
 */
export function appSendFailureOf(err: unknown): SendFailure {
  if (err instanceof ConnectError) {
    if (err.code === Code.ResourceExhausted) return "rate-limited";
    if (err.code === Code.PermissionDenied) return "forbidden";
    if (err.code === Code.Unavailable || err.code === Code.Unimplemented) return "unavailable";
  }
  return "other";
}

/**
 * How CompleteAppStepUp failed. PermissionDenied is the server's one answer
 * for a wrong, expired, used or exhausted code; the reducer tells those apart
 * from what the dialog knows itself.
 */
export function appVerifyFailureOf(err: unknown): VerifyFailure {
  if (err instanceof ConnectError) {
    if (err.code === Code.PermissionDenied) return "invalid";
    if (err.code === Code.Unavailable || err.code === Code.Unimplemented) return "unavailable";
  }
  return "network";
}

/** Why a schedule or a cancel was refused, once the code was confirmed. */
export type AppDeletionRefusal =
  /** A protected environment of the app needs its own step-up. */
  | { kind: "environment-step-up" }
  /** The app's own grant ran out before the write: a new code is needed. */
  | { kind: "app-step-up" }
  /** Anything else, in the server's words. */
  | { kind: "message"; text: string; forbidden: boolean };

export const DELETE_APP_NEEDS_ADMIN = "Deleting an app, or cancelling its deletion, needs an org owner or admin.";

/**
 * `grantLive`: whether the app step-up this dialog obtained is still within
 * its valid_until. See the header for why that decides which step-up is
 * missing.
 */
export function appDeletionRefusalOf(err: unknown, grantLive: boolean): AppDeletionRefusal {
  if (isStepUpRequired(err)) return grantLive ? { kind: "environment-step-up" } : { kind: "app-step-up" };
  const detail = cloudErrorDetail(err);
  if (err instanceof ConnectError && err.code === Code.PermissionDenied) {
    return { kind: "message", text: detail ? `${DELETE_APP_NEEDS_ADMIN} (${detail})` : DELETE_APP_NEEDS_ADMIN, forbidden: true };
  }
  return { kind: "message", text: detail || "The request failed. Try again.", forbidden: false };
}

/** A timestamp for the banner: "28 Nov 2026, 14:05", in the reader's locale and zone. */
export function formatDeletionTime(iso: string | undefined): string | null {
  if (!iso) return null;
  const date = new Date(iso);
  if (!Number.isFinite(date.getTime())) return null;
  return date.toLocaleString(undefined, { day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" });
}
