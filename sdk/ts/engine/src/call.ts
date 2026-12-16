// One unary call: mapped to an EngineError when it fails, and retried when it
// is safe to (retry.ts says when).

import type { DescMethod } from "@bufbuild/protobuf";
import { MethodOptions_IdempotencyLevel } from "@bufbuild/protobuf/wkt";
import { withRetry, type RetryPolicy } from "./retry.js";

/** Options every call takes. */
export interface CallOptions {
  /** Aborts the call (and any retry wait); it then fails as `canceled`. */
  signal?: AbortSignal;
  /** Fails the call as `deadline_exceeded` after this long. */
  timeoutMs?: number;
}

export interface CallContext {
  retry: RetryPolicy;
}

/**
 * Whether `method` may be repeated: its rpc is declared NO_SIDE_EFFECTS or
 * IDEMPOTENT, or this request carries an idempotency key.
 */
export function retrySafe(method: DescMethod, idempotencyKey: string | undefined): boolean {
  if (idempotencyKey) return true;
  return (
    method.idempotency === MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS ||
    method.idempotency === MethodOptions_IdempotencyLevel.IDEMPOTENT
  );
}

export function call<T>(
  ctx: CallContext,
  method: DescMethod,
  invoke: () => Promise<T>,
  options: CallOptions | undefined,
  idempotencyKey?: string,
): Promise<T> {
  return withRetry(invoke, retrySafe(method, idempotencyKey), ctx.retry, options?.signal);
}
