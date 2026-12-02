// Typed errors. Every rpc the SDK makes fails with an EngineError: the
// Connect code as a string, and the stable machine-readable `reason` the
// server stamps on a refusal (svcerr.WithReason, sent as the
// `x-forge-error-reason` error metadata). Branch on `reason`, never on the
// message: messages are for people and may change; reasons are a contract.

import { Code, ConnectError } from "@connectrpc/connect";
import { codeToString } from "@connectrpc/connect/protocol-connect";
import { BinaryReader, WireType } from "@bufbuild/protobuf/wire";

/** The error metadata key the server's reason travels in. */
export const REASON_HEADER = "x-forge-error-reason";
/** The error metadata key StartRun's idempotency_key_reused names the original run in. */
export const ORIGINAL_RUN_ID_HEADER = "x-reliant-original-run-id";
const RETRY_AFTER_HEADER = "retry-after";
const RETRY_INFO_TYPE = "google.rpc.RetryInfo";

/**
 * The Connect status codes, as their wire names. `unknown` is also what a
 * failure with no response (a dropped connection) arrives as.
 */
export type EngineErrorCode =
  | "canceled"
  | "unknown"
  | "invalid_argument"
  | "deadline_exceeded"
  | "not_found"
  | "already_exists"
  | "permission_denied"
  | "resource_exhausted"
  | "failed_precondition"
  | "aborted"
  | "out_of_range"
  | "unimplemented"
  | "internal"
  | "unavailable"
  | "data_loss"
  | "unauthenticated";

/**
 * The reasons Engine refuses with today. The set grows within v1, so code
 * that switches on it keeps a default branch.
 *
 * - `rate_limited`: the app key (or its org) started too many runs; wait
 *   `retryAfterMs` ({@link RateLimitedError}).
 * - `idempotency_key_reused`: the key was used within 24h for a different
 *   request ({@link IdempotencyKeyReusedError}).
 * - `idempotency_key_in_flight`: the first call with this key is still
 *   starting; retry it.
 * - `engine_not_enabled`: Reliant Engine is not enabled for the org
 *   ({@link EngineNotEnabledError}).
 * - `app_key_required`: the call needs the app key, not a person's token or
 *   an end-user session token.
 * - `person_required`: the call is for a person; no service account (and so
 *   no app key) may make it.
 * - `workflow_invalid`, `workflow_version_exists`,
 *   `workflow_version_out_of_order`, `workflow_catalog_limit`: a publish the
 *   catalog refused.
 * - `end_user_session_required`: deciding an approval or answering a question
 *   takes an end-user session token; the app key never can
 *   ({@link EndUserSessionRequiredError}).
 * - `end_user_session_not_allowed`: the call is not one an end-user session
 *   token may make.
 * - `scope_missing`: the credential lacks the scope the call needs (a session
 *   token minted without `approvals:decide`, say).
 * - `approval_not_pending`, `question_not_pending`: it was decided or
 *   answered otherwise, expired, or its run ended ({@link NotPendingError}).
 * - `org_member_decider_required`: the workflow declares `approval.decider:
 *   org_member`, so a member of your organization decides it in the Reliant
 *   app.
 */
export type EngineErrorReason =
  | "rate_limited"
  | "idempotency_key_reused"
  | "idempotency_key_in_flight"
  | "engine_not_enabled"
  | "app_key_required"
  | "person_required"
  | "workflow_invalid"
  | "workflow_version_exists"
  | "workflow_version_out_of_order"
  | "workflow_catalog_limit"
  | "end_user_session_required"
  | "end_user_session_not_allowed"
  | "scope_missing"
  | "approval_not_pending"
  | "question_not_pending"
  | "org_member_decider_required"
  // Any other reason the server sends, typed as a string so a new one never
  // breaks a build.
  | (string & {});

/** Every failure of an Engine call. */
export class EngineError extends Error {
  override name = "EngineError";
  /** The Connect status code, e.g. `"resource_exhausted"`. */
  readonly code: EngineErrorCode;
  /** The stable reason the server refused with, when it named one. */
  readonly reason: EngineErrorReason | undefined;
  /** The error's metadata (response headers and trailers). */
  readonly metadata: Headers;
  /** The ConnectError the failure arrived as. */
  override readonly cause: ConnectError;

  constructor(cause: ConnectError) {
    super(cause.rawMessage || codeToString(cause.code));
    this.cause = cause;
    this.code = codeToString(cause.code) as EngineErrorCode;
    this.metadata = cause.metadata;
    this.reason = cause.metadata.get(REASON_HEADER) || undefined;
  }

  /**
   * The EngineError `err` is. An EngineError is returned as is; anything else
   * (a ConnectError, a network TypeError, an AbortError) is converted the way
   * Connect converts it.
   */
  static from(err: unknown): EngineError {
    if (err instanceof EngineError) return err;
    // By name, not instanceof: an AbortError or TimeoutError DOMException
    // from another realm (a worker, a vm context) is still one.
    const name = typeof err === "object" && err !== null ? (err as { name?: unknown }).name : undefined;
    if (!(err instanceof ConnectError) && (name === "AbortError" || name === "TimeoutError")) {
      const message = (err as { message?: unknown }).message;
      return new EngineError(
        new ConnectError(
          typeof message === "string" && message ? message : "the operation was aborted",
          name === "AbortError" ? Code.Canceled : Code.DeadlineExceeded,
          undefined,
          undefined,
          err,
        ),
      );
    }
    const ce = ConnectError.from(err);
    switch (ce.metadata.get(REASON_HEADER)) {
      case "rate_limited":
        return new RateLimitedError(ce);
      case "idempotency_key_reused":
        return new IdempotencyKeyReusedError(ce);
      case "engine_not_enabled":
        return new EngineNotEnabledError(ce);
      case "end_user_session_required":
        return new EndUserSessionRequiredError(ce);
      case "approval_not_pending":
      case "question_not_pending":
        return new NotPendingError(ce);
    }
    return new EngineError(ce);
  }
}

/**
 * The app key, or its org's keys together, started too many runs (per minute,
 * or pending at once). Retrying after `retryAfterMs` is the fix; the SDK does
 * it for you on calls that are safe to retry.
 */
export class RateLimitedError extends EngineError {
  override name = "RateLimitedError";
  /**
   * How long the server asked the caller to wait, from its Retry-After
   * metadata or its google.rpc.RetryInfo detail. Undefined when it said
   * neither.
   */
  readonly retryAfterMs: number | undefined;

  constructor(cause: ConnectError) {
    super(cause);
    this.retryAfterMs = retryAfterMs(cause);
  }
}

/**
 * The idempotency key was used within the last 24 hours with a different
 * request. Nothing was done; `originalRunId` is the run the key started,
 * when it started one.
 */
export class IdempotencyKeyReusedError extends EngineError {
  override name = "IdempotencyKeyReusedError";
  /** The run the first call with this key started (StartRun only). */
  readonly originalRunId: string | undefined;

  constructor(cause: ConnectError) {
    super(cause);
    this.originalRunId = cause.metadata.get(ORIGINAL_RUN_ID_HEADER) || undefined;
  }
}

/**
 * Reliant Engine is not enabled for the key's organization. Engine is
 * granted per organization on request; no retry helps.
 */
export class EngineNotEnabledError extends EngineError {
  override name = "EngineNotEnabledError";
}

/**
 * Deciding an approval or answering a question takes an end-user session
 * token, and this call was made with something else: usually the app key,
 * which never decides (an automated credential never approves its own run).
 * Mint a token for the end user (`engine.endUsers.createSessionToken` with
 * `approvals:decide` or `questions:answer`) and call with
 * `new Engine({ sessionToken })`.
 */
export class EndUserSessionRequiredError extends EngineError {
  override name = "EndUserSessionRequiredError";
}

/**
 * The approval or question is no longer pending: it was decided or answered
 * differently, it expired, or its run ended. A repeat of the decision or
 * answer it already has is not this error; it succeeds with `replayed` set.
 * `reason` says which: `approval_not_pending` or `question_not_pending`.
 */
export class NotPendingError extends EngineError {
  override name = "NotPendingError";
}

/**
 * The failure of a call or stream the caller's own signal aborted: `canceled`,
 * whatever reason the signal carries.
 */
export function canceledError(reason: unknown): EngineError {
  if (reason instanceof EngineError) return reason;
  const message = typeof reason === "string" ? reason : (reason as { message?: unknown } | undefined)?.message;
  return new EngineError(
    new ConnectError(
      typeof message === "string" && message ? message : "the operation was aborted",
      Code.Canceled,
      undefined,
      undefined,
      reason,
    ),
  );
}

/** A response that lacks a field the server always sends: a server defect. */
export function missingField(field: string): EngineError {
  return new EngineError(new ConnectError(`the response has no ${field}`, Code.Internal));
}

/**
 * Whether `err` is an EngineError, and, given a reason, one refused with that
 * reason.
 */
export function isEngineError(err: unknown, reason?: EngineErrorReason): err is EngineError {
  return err instanceof EngineError && (reason === undefined || err.reason === reason);
}

/**
 * The wait the server asked for: the Retry-After metadata (delay seconds), else
 * a google.rpc.RetryInfo detail's retry_delay.
 */
export function retryAfterMs(err: ConnectError): number | undefined {
  const header = err.metadata.get(RETRY_AFTER_HEADER);
  if (header !== null && /^\s*\d+(\.\d+)?\s*$/.test(header)) return Math.round(Number(header) * 1000);
  for (const d of err.details) {
    if ("desc" in d || d.type !== RETRY_INFO_TYPE) continue;
    const ms = decodeRetryInfo(d.value);
    if (ms !== undefined) return ms;
  }
  return undefined;
}

// google.rpc.RetryInfo { google.protobuf.Duration retry_delay = 1 }, Duration
// { int64 seconds = 1; int32 nanos = 2 }. Decoded by hand so the package needs
// no google.rpc schema.
function decodeRetryInfo(bytes: Uint8Array): number | undefined {
  try {
    const r = new BinaryReader(bytes);
    while (r.pos < r.len) {
      const [field, wire] = r.tag();
      if (field !== 1 || wire !== WireType.LengthDelimited) {
        r.skip(wire, field);
        continue;
      }
      const d = new BinaryReader(r.bytes());
      let seconds = 0;
      let nanos = 0;
      while (d.pos < d.len) {
        const [f, w] = d.tag();
        if (f === 1 && w === WireType.Varint) seconds = Number(d.int64());
        else if (f === 2 && w === WireType.Varint) nanos = d.int32();
        else d.skip(w, f);
      }
      return seconds * 1000 + Math.round(nanos / 1e6);
    }
  } catch {
    // A detail we cannot read says nothing.
  }
  return undefined;
}
