// Copyright (c) 2025 Reliant Labs

/**
 * What an observability failure MEANS to the reader, which is not what its
 * Connect code says.
 *
 *   not-set-up   FailedPrecondition. The org has no tenant on the observability
 *                stack yet (control-plane provisions one per org). Nothing is
 *                broken and retrying will not help; the page explains it.
 *   denied       PermissionDenied / Unauthenticated. The caller may not read
 *                this environment's telemetry.
 *   invalid      InvalidArgument. Almost always the free-text query — the
 *                server's parse error is the message worth showing, next to
 *                the box that caused it.
 *   over-quota   ResourceExhausted carrying the quota answer (quota.ts). The
 *                org's hourly ClickHouse query allowance is used up; it
 *                refills at the top of the hour and the console says when.
 *   busy         any other ResourceExhausted: too many reads in flight, or a
 *                query that touched too much data. A narrower query fits.
 *   too-broad    DeadlineExceeded. The query ran out of time; a narrower
 *                window or filter usually fixes it.
 *   unavailable  everything else: the stack is down, a network blip.
 */

import { BinaryReader, WireType } from "@bufbuild/protobuf/wire";
import { Code, ConnectError } from "@connectrpc/connect";

import { hasErrorReason } from "@/lib/errorReasons";

import { quotaOf } from "./quota";

export type ObsErrorKind = "not-set-up" | "denied" | "invalid" | "over-quota" | "busy" | "too-broad" | "unavailable";

/**
 * A filter the control plane answered without. Protobuf servers ignore request
 * fields they do not know, so a control plane older than a filter answers it
 * UNFILTERED, and those rows must never be shown as narrowed. The read that
 * notices (observability-queries) throws this instead of returning them. It
 * reads as `invalid`: never retried, and drawn with its own copy (ObsError).
 */
export class FilterUnsupportedError extends Error {
  /** What the filter narrows by, for the copy: "user", "browser session". */
  readonly filter: string;
  /** What was being listed: "traces", "issues". */
  readonly subject: string;

  constructor(filter: string, subject: string) {
    super(`This control plane can't filter ${subject} by ${filter} yet: it answered without the filter, so its results are not shown.`);
    this.name = "FilterUnsupportedError";
    this.filter = filter;
    this.subject = subject;
  }
}

export function obsErrorKind(error: unknown): ObsErrorKind {
  if (error instanceof FilterUnsupportedError) return "invalid";
  if (!(error instanceof ConnectError)) return "unavailable";
  switch (error.code) {
    case Code.FailedPrecondition:
      return "not-set-up";
    case Code.PermissionDenied:
    case Code.Unauthenticated:
      return "denied";
    case Code.InvalidArgument:
      return "invalid";
    case Code.ResourceExhausted:
      return quotaOf(error) ? "over-quota" : "busy";
    case Code.DeadlineExceeded:
      return "too-broad";
    default:
      return "unavailable";
  }
}

/** The server's own words, without Connect's `[code]` prefix. */
export function obsErrorMessage(error: unknown): string {
  if (error instanceof ConnectError) return error.rawMessage || error.message.replace(/^\[[^\]]+\]\s*/, "");
  if (error instanceof Error) return error.message;
  return "";
}

/**
 * The console's concurrent-read cap (control-plane obsratelimit.InFlight): a
 * ResourceExhausted with reason `in_flight_limit`. Not the hourly quota, which
 * shares the code, and not a fault: a slot frees as soon as one of the user's
 * own reads finishes, so the answer is "wait and ask again", never "give up".
 */
export function isInFlightLimit(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.ResourceExhausted && !quotaOf(error) && hasErrorReason(error, "in_flight_limit");
}

const IN_FLIGHT_BASE_MS = 1_000;
const IN_FLIGHT_CAP_MS = 16_000;
const DEFAULT_BASE_MS = 1_000;
const DEFAULT_CAP_MS = 30_000;

/**
 * How long a read the server refused for its concurrent-read cap waits before
 * asking again: never less than the server's own RetryInfo / Retry-After, plus
 * a random share of an exponentially growing window, so refused reads spread
 * out instead of returning together. `random` is injectable for tests.
 */
export function inFlightRetryDelayMs(failureCount: number, error: unknown, random: () => number = Math.random): number {
  const floor = retryAfterMs(error) ?? 0;
  const window = Math.min(IN_FLIGHT_BASE_MS * 2 ** failureCount, IN_FLIGHT_CAP_MS);
  return Math.round(floor + random() * window);
}

/** The retryDelay of every query: React Query's own ladder, except for the in-flight refusal, which is paced by the server's answer. */
export function obsRetryDelay(failureCount: number, error: unknown): number {
  return isInFlightLimit(error) ? inFlightRetryDelayMs(failureCount, error) : Math.min(DEFAULT_BASE_MS * 2 ** failureCount, DEFAULT_CAP_MS);
}

const RETRY_INFO_TYPE = "google.rpc.RetryInfo";
/** A server asking for a longer pause than this is a bad clock or a bad header. */
const MAX_RETRY_AFTER_MS = 60_000;

/** google.rpc.RetryInfo { Duration retry_delay = 1 } → milliseconds, or null when it carries none. */
function retryInfoMs(bytes: Uint8Array): number | null {
  try {
    const info = new BinaryReader(bytes);
    while (info.pos < info.len) {
      const [field, wire] = info.tag();
      if (field !== 1 || wire !== WireType.LengthDelimited) {
        info.skip(wire, field);
        continue;
      }
      const duration = new BinaryReader(info.bytes());
      let seconds = 0;
      let nanos = 0;
      while (duration.pos < duration.len) {
        const [f, w] = duration.tag();
        if (f === 1 && w === WireType.Varint) seconds = Number(duration.int64());
        else if (f === 2 && w === WireType.Varint) nanos = duration.int32();
        else duration.skip(w, f);
      }
      return seconds * 1000 + nanos / 1e6;
    }
  } catch {
    // A detail that does not decode is no detail.
  }
  return null;
}

/**
 * How long the server asked the caller to wait, in ms, or null when it did not
 * say. The typed RetryInfo detail travels in the error body, so any origin can
 * read it; the `Retry-After` header is the fallback (a browser reads it only
 * same-origin or when the server exposes it).
 */
export function retryAfterMs(error: unknown): number | null {
  if (!(error instanceof ConnectError)) return null;
  let ms: number | null = null;
  for (const detail of error.details) {
    if ("type" in detail && detail.type === RETRY_INFO_TYPE) {
      ms = retryInfoMs(detail.value);
      if (ms !== null) break;
    }
  }
  if (ms === null) {
    const header = Number(error.metadata.get("retry-after"));
    if (error.metadata.has("retry-after") && Number.isFinite(header) && header >= 0) ms = header * 1000;
  }
  return ms === null ? null : Math.min(Math.max(ms, 0), MAX_RETRY_AFTER_MS);
}

/**
 * A not-set-up answer is a fact about the org, not a fault: never retry it, nor
 * any other answer the server gave on purpose.
 *
 * The one exception is the concurrent-read cap (`in_flight_limit`): it is not
 * an answer about the read but about how many are running, it clears by
 * itself, and it is retried WITHOUT a count limit. React Query bounds the
 * wait: it stops retrying the moment the last observer unmounts, and pauses
 * retries while the tab is hidden. The hourly quota is a different
 * ResourceExhausted (isInFlightLimit excludes it) and is never retried.
 */
export function obsRetry(failureCount: number, error: unknown): boolean {
  if (isInFlightLimit(error)) return true;
  const kind = obsErrorKind(error);
  if (kind !== "unavailable") return false;
  return failureCount < 1;
}

/**
 * What an AlertingService failure means. Alerting adds two answers the query
 * service does not give:
 *
 *   not-configured  reason observability_not_configured: this control
 *                   plane runs no Alertmanager yet (hosted
 *                   observability is off). Explained, never retried.
 *   in-use          FailedPrecondition on a receiver delete: a route in the
 *                   code still names it.
 *
 * Everything else reads as obsErrorKind does; PermissionDenied on a mutation
 * means the caller is a member but not an admin.
 */
export type AlertingErrorKind = ObsErrorKind | "not-configured" | "in-use";

export function alertingErrorKind(error: unknown): AlertingErrorKind {
  if (error instanceof ConnectError) {
    if (hasErrorReason(error, "observability_not_configured")) return "not-configured";
    if (error.code === Code.FailedPrecondition) return "in-use";
  }
  return obsErrorKind(error);
}

/** Never retry an answer alerting gave on purpose (not configured, not allowed). */
export function alertingRetry(failureCount: number, error: unknown): boolean {
  const kind = alertingErrorKind(error);
  if (kind !== "unavailable") return false;
  return failureCount < 1;
}

/**
 * What a DeliveryInsightsService failure means. Both of its refusals are
 * PermissionDenied, and they ask for different things of the reader:
 *
 *   not-member       reason not_org_member: the org itself is closed to the
 *                    caller; no narrowing helps.
 *   env-unavailable  "one or more environments are not available to this
 *                    organization": an env id in scope is missing, deleted or
 *                    another org's (the server words all three the same, so
 *                    as not to reveal another org's environments). Widening to
 *                    every environment does help.
 *
 * Everything else reads as obsErrorKind does.
 */
export type DeliveryErrorKind = ObsErrorKind | "not-member" | "env-unavailable";

export function deliveryErrorKind(error: unknown): DeliveryErrorKind {
  if (hasErrorReason(error, "not_org_member")) return "not-member";
  if (error instanceof ConnectError && error.code === Code.PermissionDenied) {
    const message = error.rawMessage || error.message;
    if (/environments? .*not available/i.test(message)) return "env-unavailable";
  }
  return obsErrorKind(error);
}

/** An older control plane without the rpc, or one that has it but runs without the reader behind it. */
function notOnThisServer(error: unknown): boolean {
  if (!(error instanceof ConnectError)) return false;
  if (error.code === Code.Unimplemented) return true;
  return error.code === Code.Unavailable && /not configured/i.test(error.rawMessage || error.message);
}

/**
 * What an IssuesService failure means. Issues add three answers:
 *
 *   not-configured  Unimplemented (a control plane from before issues) or
 *                   Unavailable "issues are not configured on this server".
 *                   Explained in place, never retried.
 *   conflict        Aborted on a triage: the issue changed since it was read
 *                   (expected_version is stale). The view refetches and shows
 *                   what changed; it never re-sends over the other change.
 *   not-found       NotFound: no such issue, or one in an org the caller is
 *                   not in (the server does not tell the two apart).
 *
 * Everything else reads as obsErrorKind does.
 */
export type IssuesErrorKind = ObsErrorKind | "not-configured" | "conflict" | "not-found";

export function issuesErrorKind(error: unknown): IssuesErrorKind {
  if (notOnThisServer(error)) return "not-configured";
  if (error instanceof ConnectError) {
    if (error.code === Code.Aborted) return "conflict";
    if (error.code === Code.NotFound) return "not-found";
  }
  return obsErrorKind(error);
}

export function issuesRetry(failureCount: number, error: unknown): boolean {
  if (isInFlightLimit(error)) return true;
  if (issuesErrorKind(error) !== "unavailable") return false;
  return failureCount < 1;
}

/**
 * What a GetReleaseHealth failure means:
 *
 *   not-available  Unimplemented (an older control plane) or Unavailable
 *                  "release health is not configured on this server": an
 *                  inline note, not an error page.
 *   not-found      NotFound: the environment never had that promotion.
 *
 * Everything else reads as obsErrorKind does.
 */
export type ReleaseHealthErrorKind = ObsErrorKind | "not-available" | "not-found";

export function releaseHealthErrorKind(error: unknown): ReleaseHealthErrorKind {
  if (notOnThisServer(error)) return "not-available";
  if (error instanceof ConnectError && error.code === Code.NotFound) return "not-found";
  return obsErrorKind(error);
}

export function releaseHealthRetry(failureCount: number, error: unknown): boolean {
  if (isInFlightLimit(error)) return true;
  if (releaseHealthErrorKind(error) !== "unavailable") return false;
  return failureCount < 1;
}

/**
 * What a data browser read (AppDatabaseService: ListBrowsableDatabases,
 * DescribeDatabase, BrowseTable) failure means. The service header's
 * admission order, read for the person in front of it:
 *
 *   not-configured  Unimplemented (a control plane from before the browser)
 *                   or Unavailable "not configured": explained, never retried.
 *   denied          PermissionDenied: no db:query grant, a deny policy, a
 *                   machine credential on an audited environment, or another
 *                   org's environment. The page names the db:query grant.
 *   confirmation    FailedPrecondition, reason confirmation_required: the
 *                   environment is audited and the read carried no reason.
 *                   The page asks for one; never shown as a fault.
 *   shape-unknown   FailedPrecondition, reason shape_unknown: the environment
 *                   has recorded no release shape yet, so which databases it
 *                   has is not known. A deploy records it.
 *   unreachable     FailedPrecondition otherwise (datasource_unreachable, no
 *                   managed database): a fact about the environment.
 *   not-found       NotFound: no such environment, database or readable table
 *                   (the server words them alike, on purpose).
 *   waking          reason database_waking (Unavailable): the platform had put
 *                   the database to sleep, and this read woke it. It accepts
 *                   reads in about a minute; the page asks again by itself,
 *                   paced by the server's Retry-After.
 *   held            reason database_held (FailedPrecondition): an owner's
 *                   stop or a billing hold keeps the database down. Nothing
 *                   was woken, and retrying does not help.
 *   asleep          reason database_asleep: the database sleeps and this read
 *                   was not one that wakes it (a background panel). Asking
 *                   again from the browser does.
 *   busy            ResourceExhausted (rate_limited, query_in_flight).
 *   too-slow        DeadlineExceeded: the statement ran out of time; a filter
 *                   on an indexed column usually fixes it.
 *   invalid         InvalidArgument: a filter value the column's type cannot
 *                   take, or a column that is not readable. The server's
 *                   words are the useful part.
 *   unavailable     everything else: the database or the control plane did
 *                   not answer.
 */
export type DataBrowserErrorKind =
  | "not-configured"
  | "denied"
  | "confirmation"
  | "shape-unknown"
  | "unreachable"
  | "waking"
  | "held"
  | "asleep"
  | "not-found"
  | "busy"
  | "too-slow"
  | "invalid"
  | "unavailable";

export function dataBrowserErrorKind(error: unknown): DataBrowserErrorKind {
  if (notOnThisServer(error)) return "not-configured";
  if (!(error instanceof ConnectError)) return "unavailable";
  // The sleep answers (control-plane appdb, design-db-sleep §4), by reason
  // whatever the code: an older server words them as plain Unavailable.
  if (hasErrorReason(error, "database_waking")) return "waking";
  if (hasErrorReason(error, "database_held")) return "held";
  if (hasErrorReason(error, "database_asleep")) return "asleep";
  switch (error.code) {
    case Code.PermissionDenied:
    case Code.Unauthenticated:
      return "denied";
    case Code.FailedPrecondition:
      if (hasErrorReason(error, "confirmation_required")) return "confirmation";
      return hasErrorReason(error, "shape_unknown") ? "shape-unknown" : "unreachable";
    case Code.NotFound:
      return "not-found";
    case Code.ResourceExhausted:
      return "busy";
    case Code.DeadlineExceeded:
      return "too-slow";
    case Code.InvalidArgument:
      return "invalid";
    default:
      return "unavailable";
  }
}

/** How many times a read that woke a sleeping database asks again (at the server's 10s, about 90s in all). */
export const WAKE_RETRIES = 9;

/**
 * Retry only what clears by itself: a database waking up (paced by the
 * server's Retry-After, about a minute and a half in all), a read already in flight (paced by the
 * server's Retry-After, at most a few times: every BrowseTable is an audit
 * row) and one transport blip. Every other answer was given on purpose.
 */
export function dataBrowserRetry(failureCount: number, error: unknown): boolean {
  const kind = dataBrowserErrorKind(error);
  if (kind === "busy") return hasErrorReason(error, "query_in_flight") && failureCount < 3;
  // A wake takes about a minute: keep asking at the server's pace (10s) for
  // up to WAKE_RETRIES, so the page fills in by itself; the frame says so.
  if (kind === "waking") return failureCount < WAKE_RETRIES;
  return kind === "unavailable" && failureCount < 1;
}

export function dataBrowserRetryDelay(failureCount: number, error: unknown): number {
  return retryAfterMs(error) ?? Math.min(DEFAULT_BASE_MS * 2 ** failureCount, DEFAULT_CAP_MS);
}

/**
 * What a RumService failure means. Sessions add two answers:
 *
 *   not-configured  Unimplemented (a control plane from before sessions) or
 *                   Unavailable "sessions are not configured on this server".
 *                   Explained in place, never retried.
 *   not-found       NotFound: no such session in the scope — none at all, or
 *                   one of another environment or service (the server words
 *                   them the same).
 *
 * Everything else reads as obsErrorKind does.
 */
export type RumErrorKind = ObsErrorKind | "not-configured" | "not-found";

export function rumErrorKind(error: unknown): RumErrorKind {
  if (notOnThisServer(error)) return "not-configured";
  if (error instanceof ConnectError && error.code === Code.NotFound) return "not-found";
  return obsErrorKind(error);
}

export function rumRetry(failureCount: number, error: unknown): boolean {
  if (isInFlightLimit(error)) return true;
  if (rumErrorKind(error) !== "unavailable") return false;
  return failureCount < 1;
}
