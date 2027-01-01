// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// This module is also the package's SECOND ENTRY POINT, published as
// "@reliantlabs/forge-web-runtime/interceptors". It is the DOM-free, React-free
// half of the runtime: the transport layer and nothing else. Importing it
// pulls in exactly ./errors, ./trace, ./telemetry-gate,
// ./interaction-context, ./rpc-failure-log, ./rpc-span, ./rpc-forensics,
// ./release and ./runtime-config —
// no React, no @types/react, no window/document. That matters for React
// Native, where Expo pins React 18 while the package's components are typed
// against React 19: a mobile app importing the full barrel would typecheck
// the components it never renders and fail. Everything re-exported at the bottom of this file is part of
// this entry point's surface; keep it React-free (guarded by
// interceptors-entry.test.ts).
//
// The Connect transport interceptor stack. This is the one place every
// frontend→backend call flows through, composed once and handed to
// createConnectTransport by the app's own connect module. Order (outermost
// first):
//
//   error-normalize → release → [per-service] → auth → brand headers →
//   rpc span → traceparent
//
// release is the release handshake (release.ts): it sends the release this
// tab loaded, reads the service's, and offers an update or reloads when they
// differ. It sits inside error-normalize so it reads the service's raw error
// metadata (client_outdated), and outside the rpc span so the span records
// the header it set.
//
// [per-service] is the app's own: RuntimeInterceptorConfig.serviceInterceptors,
// each list scoped to one service by forService (below), absent when unset.
//
// error-normalize is outermost so every caller sees a typed
// ConnectClientError instead of a raw ConnectError. The rpc span stage
// (rpc-span.ts) sits directly outside traceparent: the span it opens is the
// context the traceparent is written from, so the server's span is its
// descendant in the same trace.
//
// RETRY OWNERSHIP — read before adding a retry layer.
// The single retry owner is the app's React Query client: it
// structurally knows reads from writes, so it retries transient READ
// failures and NEVER retries a mutation — no duplicate writes. Each React
// Query retry re-runs the queryFn, which re-runs this whole interceptor
// chain (fresh token + traceparent), so nothing is lost by not retrying
// here. `retryInterceptor` below is therefore NOT in the default chain; it
// stays exported (idempotency-gated) only for callers who use the raw
// transport OUTSIDE React Query. Putting it back in the default chain would
// stack two retry layers AND retry non-idempotent mutations — the bug this
// split fixed.
import { MethodOptions_IdempotencyLevel } from "@bufbuild/protobuf/wkt";
import { Code } from "@connectrpc/connect";
import { context } from "@opentelemetry/api";

import { ConnectClientError, normalizeError } from "./errors.js";
import { stampCallEntry } from "./interaction-context.js";
import {
  installChunkRecovery,
  releaseInterceptor,
  type ReleaseHandshakeConfig,
} from "./release.js";
import { logRpcFailure } from "./rpc-failure-log.js";
import { rpcSpanInterceptor } from "./rpc-span.js";
import { telemetryReady } from "./telemetry-gate.js";
import { injectTraceContext, traceIdFrom } from "./trace.js";

import type {
  Interceptor,
  UnaryRequest,
  StreamRequest,
} from "@connectrpc/connect";

/**
 * RuntimeInterceptorConfig is the seam the app wires its runtime dependencies
 * through. Everything is optional: an unconfigured chain still propagates
 * traceparent and normalizes errors.
 */
export interface RuntimeInterceptorConfig {
  /** Returns the current bearer token, or null when unauthenticated. */
  getToken?: () => Promise<string | null> | string | null;
  /** Returns the active brand, attached as the X-Brand header. */
  getBrand?: () => string | null | undefined;
  /** Invoked with the typed error on every failed RPC (telemetry sink). */
  onError?: (err: ConnectClientError) => void;
  /** Max transparent retries for retryable unary failures. Default 2. */
  maxRetries?: number;
  /** Base backoff in ms; grows exponentially with jitter. Default 200. */
  retryBaseMs?: number;
  /**
   * Record one client span per RPC (rpc-span.ts). Default true; it records
   * only while a tracer provider is registered. false leaves the stage out.
   */
  rpcSpans?: boolean;
  /**
   * Attach a redacted `forge.forensics` event to a failed RPC's span
   * (rpc-forensics.ts). Default true. initBrowserTelemetry's
   * `rpcForensics: false` turns it off page-wide as well.
   */
  rpcForensics?: boolean;
  /**
   * Interceptors for ONE service's calls, keyed by the service's
   * fully-qualified proto name (`DescService.typeName`, e.g.
   * "obs.v1.ObservabilityService"). Each list runs, in order, only for that
   * service's RPCs, as `forService(name, ...list)`; other services' calls
   * pass straight through. They sit inside error-normalize and the release stage, ahead
   * of auth, the rpc span and traceparent: what they throw reaches callers
   * as a ConnectClientError, a header they set is on the wire, and time a
   * stage spends waiting (a scheduler, a quota guard) is not counted in the
   * RPC's span.
   */
  serviceInterceptors?: Readonly<Record<string, readonly Interceptor[]>>;
  /**
   * The release handshake (release.ts): send the release this tab loaded,
   * read the service's, prompt or reload on a mismatch, and reload once on a
   * failed chunk load. Every setting defaults to the runtime config forge
   * renders from the frontend's `skew` declaration (FORGE_RELEASE,
   * SKEW_RELOAD, …), so leave it unset. `false` leaves the stage — and the
   * chunk-load recovery — out.
   */
  release?: ReleaseHandshakeConfig | false;
}

/**
 * A service an interceptor is scoped to: its fully-qualified proto name, or
 * its descriptor (anything with a `typeName`, as generated `*Service`
 * descriptors have).
 */
export type ServiceRef = string | { readonly typeName: string };

/**
 * forService scopes interceptors to the RPCs of the named service(s): for
 * those calls it runs them, in order (the first outermost), and for every
 * other call it is a pass-through. It is plain Connect, so the result goes
 * anywhere an Interceptor does:
 *
 *   createConnectTransport({
 *     baseUrl,
 *     interceptors: [
 *       ...buildRuntimeInterceptors(),
 *       forService(ObservabilityService, pollHeader, quotaGuard),
 *     ],
 *   });
 *
 * Prefer RuntimeInterceptorConfig.serviceInterceptors when the chain comes
 * from buildRuntimeInterceptors: it places them inside error-normalize and
 * ahead of the rpc span, which an interceptor appended at the end is not.
 */
export function forService(
  services: ServiceRef | readonly ServiceRef[],
  ...interceptors: Interceptor[]
): Interceptor {
  const list: readonly ServiceRef[] = Array.isArray(services)
    ? services
    : [services as ServiceRef];
  const names = new Set(
    list.map((s) => (typeof s === "string" ? s : s.typeName)),
  );
  return (next) => {
    const scoped = interceptors.reduceRight<typeof next>(
      (inner, interceptor) => interceptor(inner),
      next,
    );
    return (req) => {
      const service = (req as Partial<UnaryRequest>).service?.typeName;
      return service !== undefined && names.has(service)
        ? scoped(req)
        : next(req);
    };
  };
}

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

/**
 * Chooses, at call entry, the trace this call joins: the caller's active span,
 * or the open interaction (interaction.ts). Every runtime interceptor already
 * does this on entry when no earlier stage has, so a chain whose outermost
 * stage is one of them — buildRuntimeInterceptors, which starts with
 * errorNormalizeInterceptor — needs nothing more. Put this one FIRST in a
 * chain whose outer stages are the app's own and await before any runtime
 * stage runs; a choice made after that await could put the call in an
 * interaction the user started while it waited.
 */
export function interactionContextInterceptor(): Interceptor {
  return (next) => (req) => {
    stampCallEntry(req.header);
    return next(req);
  };
}

/** Attaches the bearer token from the app's auth provider. */
export function authInterceptor(cfg: RuntimeInterceptorConfig): Interceptor {
  return (next) => async (req) => {
    stampCallEntry(req.header);
    const parent = context.active();
    const token = cfg.getToken ? await cfg.getToken() : null;
    if (token) {
      req.header.set("Authorization", `Bearer ${token}`);
    }
    // Browser stack context managers cannot carry context through native
    // await. Restore the caller's context before entering the next boundary.
    return context.with(parent, () => next(req));
  };
}

/** Attaches brand context headers when the app supplies them. */
export function headerInterceptor(cfg: RuntimeInterceptorConfig): Interceptor {
  return (next) => async (req) => {
    stampCallEntry(req.header);
    const brand = cfg.getBrand?.();
    if (brand) {
      req.header.set("X-Brand", brand);
    }
    return next(req);
  };
}

/**
 * Propagates a W3C traceparent so the backend (otelconnect + otelhttp) joins
 * the same distributed trace. Always emits a valid header — see trace.ts.
 *
 * While browser telemetry is still starting it waits (bounded; see
 * telemetry-gate.ts) so the call is made through the SDK's patched fetch and
 * its traceparent names a span the browser really exports.
 *
 * The call is parented on the context chosen when it entered the chain
 * (interactionContextInterceptor): the caller's active span, or the open
 * interaction (interaction.ts). That context is restored around next() so the
 * SDK's fetch span, opened synchronously when fetch() is called, is its child. A call whose fetch() comes after an await (a server
 * stream: connect-web awaits the body first) is carried the rest of the way by
 * the fetch shim the `/telemetry` subpath installs; see interaction-context.ts.
 */
export function traceInterceptor(): Interceptor {
  return (next) => async (req) => {
    const parent = stampCallEntry(req.header);
    await telemetryReady();
    return context.with(parent, () => {
      injectTraceContext(req.header, parent);
      return next(req);
    });
  };
}

/** Converts any thrown failure into a typed ConnectClientError. */
export function errorNormalizeInterceptor(
  cfg: RuntimeInterceptorConfig,
): Interceptor {
  return (next) => async (req) => {
    // Outermost in buildRuntimeInterceptors, so this is call entry.
    stampCallEntry(req.header);
    try {
      return await next(req);
    } catch (err) {
      // traceInterceptor (innermost) has written the traceparent onto this
      // same request by now: the fallback when the server sent no
      // traceresponse.
      const normalized = normalizeError(
        err,
        traceIdFrom(req.header.get("traceparent")),
      );
      // Into the dev log, when one is installed (rpc-failure-log.ts). A
      // cancelled call — navigation, unmount, a superseded query — broke
      // nothing, and stays out of it as it stays out of telemetry's errors.
      if (normalized.code !== Code.Canceled) {
        logRpcFailure({
          procedure: procedureOf(req),
          codeName: normalized.codeName,
          reason: normalized.reason,
          message: normalized.message,
          traceId: normalized.traceId,
        });
      }
      cfg.onError?.(normalized);
      throw normalized;
    }
  };
}

/** "/pkg.v1.Service/Method": the procedure as the server logs it. */
function procedureOf(req: UnaryRequest | StreamRequest): string {
  const service = (req as Partial<UnaryRequest>).service?.typeName;
  const method = (req as Partial<UnaryRequest>).method?.name;
  if (service && method) return `/${service}/${method}`;
  try {
    return new URL(req.url).pathname;
  } catch {
    return req.url || "unknown";
  }
}

/**
 * retryEligible reports whether a request is SAFE to retry transparently:
 * a no-side-effects / idempotent method (declared via proto
 * `idempotency_level`), or one carrying an explicit Idempotency-Key header.
 * A plain mutation (the default IDEMPOTENCY_UNKNOWN) is never retried, so a
 * transparent retry can't produce a duplicate write.
 */
function retryEligible(req: UnaryRequest | StreamRequest): boolean {
  const level = req.method.idempotency;
  if (
    level === MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS ||
    level === MethodOptions_IdempotencyLevel.IDEMPOTENT
  ) {
    return true;
  }
  return req.header.has("Idempotency-Key");
}

/**
 * Transparently retries retryable failures with exponential backoff +
 * jitter — for IDEMPOTENT requests ONLY (see retryEligible). NOT part of the
 * default chain: React Query owns retries (see the retry-ownership note at
 * the top of this file). Exported for callers using the raw transport
 * outside React Query. Streaming RPCs are never retried (a partially-
 * consumed stream can't be safely replayed).
 */
export function retryInterceptor(cfg: RuntimeInterceptorConfig): Interceptor {
  const max = cfg.maxRetries ?? 2;
  const base = cfg.retryBaseMs ?? 200;
  return (next) => async (req) => {
    stampCallEntry(req.header);
    if (req.stream || !retryEligible(req)) {
      return next(req);
    }
    let attempt = 0;
    for (;;) {
      try {
        return await next(req);
      } catch (err) {
        const normalized =
          err instanceof ConnectClientError ? err : normalizeError(err);
        if (attempt >= max || !normalized.retryable) {
          throw normalized;
        }
        const backoff = base * 2 ** attempt + Math.random() * base;
        await sleep(backoff);
        attempt++;
      }
    }
  };
}

/**
 * buildRuntimeInterceptors composes the full stack in the correct order.
 * Pass the result to createConnectTransport's `interceptors` option.
 *
 * retryInterceptor is deliberately NOT included — React Query is the single
 * retry owner (see the retry-ownership note at the top of this file).
 *
 * `cfg.serviceInterceptors` adds one forService stage per service, directly
 * inside the release stage (RuntimeInterceptorConfig.serviceInterceptors).
 *
 * It also installs the page's chunk-load recovery (installChunkRecovery)
 * unless `cfg.release` is false.
 */
export function buildRuntimeInterceptors(
  cfg: RuntimeInterceptorConfig = {},
): Interceptor[] {
  if (cfg.release !== false) {
    // Page-level, once: a failed chunk load reloads the page whatever RPC
    // (if any) is in flight. A no-op without a window.
    installChunkRecovery(cfg.release ?? {});
  }
  return [
    errorNormalizeInterceptor(cfg),
    ...(cfg.release === false ? [] : [releaseInterceptor(cfg.release ?? {})]),
    ...Object.entries(cfg.serviceInterceptors ?? {})
      .filter(([, list]) => list.length > 0)
      .map(([service, list]) => forService(service, ...list)),
    authInterceptor(cfg),
    headerInterceptor(cfg),
    ...(cfg.rpcSpans === false
      ? []
      : [rpcSpanInterceptor({ forensics: cfg.rpcForensics })]),
    traceInterceptor(),
  ];
}

// ── The rest of the transport-layer surface ──────────────────────────────
//
// These belong to this entry point because the interceptor stack's contract
// is expressed in them: errorNormalizeInterceptor THROWS ConnectClientError
// and RuntimeInterceptorConfig.onError RECEIVES one, so a consumer cannot
// write a handler without the type; setTraceSampled is traceInterceptor's
// only knob. A consumer of "@reliantlabs/forge-web-runtime/interceptors" must
// never have to fall back to the React-typed barrel to complete the job.

export {
  codeName,
  ConnectClientError,
  FORGE_ERROR_REASON_HEADER,
  isRetryableCode,
  normalizeError,
  userMessage,
} from "./errors.js";

export {
  formatRpcFailure,
  setRpcFailureSink,
  type RpcFailure,
  type RpcFailureSink,
} from "./rpc-failure-log.js";

export {
  RPC_TRACER_NAME,
  rpcSpanInterceptor,
  type RpcSpanOptions,
} from "./rpc-span.js";

export {
  CLIENT_OUTDATED_REASON,
  installChunkRecovery,
  isChunkLoadError,
  onUpdateAvailable,
  RELEASE_CONFIG_KEYS,
  RELEASE_HEADER,
  RELEASE_SEQ_HEADER,
  releaseInterceptor,
  resolveReleaseHandshake,
  UPDATE_AVAILABLE_EVENT,
  type ReleaseHandshakeConfig,
  type SkewReload,
  type UpdateAvailable,
} from "./release.js";

export {
  freshTraceparent,
  injectTraceContext,
  setTraceSampled,
  traceIdFrom,
  TRACEPARENT_RE,
  TRACERESPONSE_HEADER,
} from "./trace.js";
