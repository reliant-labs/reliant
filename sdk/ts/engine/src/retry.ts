// Automatic retry, for calls that are safe to repeat.
//
// A call is retried only when repeating it cannot do anything twice:
//   - it carries an idempotency key (StartRun, PublishWorkflow), which the
//     server dedupes for 24 hours; or
//   - its rpc is declared idempotent in the proto (`idempotency_level`
//     NO_SIDE_EFFECTS for the reads, IDEMPOTENT for UpsertEndUser and
//     DeleteEndUser).
// Anything else (StartRun without a key, CancelRun, CreateSessionToken, the
// webhook endpoint writes) is never retried: a failure that arrives after the
// server acted would otherwise act twice.
//
// And only on a failure worth repeating: `rate_limited` (after the wait the
// server asked for), `idempotency_key_in_flight`, `unavailable`, `aborted` and
// `unknown` (how a dropped connection arrives). Everything else is the
// caller's to fix, and retrying it would only repeat the refusal.

import { EngineError, RateLimitedError, canceledError } from "./errors.js";

/** How the SDK retries a call that is safe to retry. */
export interface RetryOptions {
  /** Attempts in all, the first included. Default 4. */
  maxAttempts?: number;
  /** The first backoff; each later one doubles, with jitter. Default 250ms. */
  initialDelayMs?: number;
  /** The longest backoff. Default 20s. */
  maxDelayMs?: number;
  /**
   * The longest Retry-After the SDK waits out by itself. A `rate_limited`
   * refusal asking for longer is thrown at once, so the caller decides.
   * Default 60s.
   */
  maxRetryAfterMs?: number;
}

const DEFAULTS: Required<RetryOptions> = {
  maxAttempts: 4,
  initialDelayMs: 250,
  maxDelayMs: 20_000,
  maxRetryAfterMs: 60_000,
};

/** The resolved policy; `false` turns retries off. */
export type RetryPolicy = Required<RetryOptions> | false;

export function resolveRetry(options: RetryOptions | false | undefined): RetryPolicy {
  if (options === false) return false;
  return { ...DEFAULTS, ...options };
}

/** Whether `err` is worth repeating a safe call for. */
export function isTransient(err: EngineError): boolean {
  switch (err.code) {
    case "unavailable":
    case "unknown":
      return true;
    case "aborted":
      // idempotency_key_in_flight, and any other concurrency abort.
      return true;
    case "resource_exhausted":
      // Only the rate limit passes; a spend cap or a catalog limit does not.
      return err.reason === "rate_limited";
    default:
      return false;
  }
}

/**
 * The wait before attempt `attempt + 1` (attempt counts from 1), or undefined
 * when the refusal asks for a wait longer than the policy allows.
 */
export function backoffMs(policy: Required<RetryOptions>, attempt: number, err: EngineError): number | undefined {
  if (err instanceof RateLimitedError && err.retryAfterMs !== undefined) {
    return err.retryAfterMs <= policy.maxRetryAfterMs ? err.retryAfterMs : undefined;
  }
  const ceiling = Math.min(policy.maxDelayMs, policy.initialDelayMs * 2 ** (attempt - 1));
  // Equal jitter: never zero, never more than the ceiling.
  return ceiling / 2 + Math.random() * (ceiling / 2);
}

/**
 * Run `call`, retrying it under `policy` when `safe`. Every failure is thrown
 * as an EngineError.
 */
export async function withRetry<T>(
  call: () => Promise<T>,
  safe: boolean,
  policy: RetryPolicy,
  signal?: AbortSignal,
): Promise<T> {
  for (let attempt = 1; ; attempt++) {
    try {
      return await call();
    } catch (e) {
      const err = EngineError.from(e);
      if (!safe || policy === false || attempt >= policy.maxAttempts || !isTransient(err) || signal?.aborted) {
        throw err;
      }
      const wait = backoffMs(policy, attempt, err);
      if (wait === undefined) throw err;
      await sleep(wait, signal);
    }
  }
}

/** Resolves after `ms`, or rejects as canceled when `signal` aborts first. */
export function sleep(ms: number, signal?: AbortSignal): Promise<void> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(canceledError(signal.reason));
      return;
    }
    const onAbort = () => {
      clearTimeout(timer);
      reject(canceledError(signal?.reason));
    };
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", onAbort);
      resolve();
    }, ms);
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}
