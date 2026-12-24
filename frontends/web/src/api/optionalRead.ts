/**
 * A read the page can do without: a server that does not implement it is an
 * answer ("absent here"), not a failure.
 *
 * A surface can ship before the rpc it reads is served (WaitService/ListWaits,
 * whose handler refused every call while the transcript stood in for it). The
 * caller already falls back, but the transport reported each refusal as an
 * exception, and React Query asked again and again: a query that failed with
 * no data is stale whatever its staleTime, so every mount, window focus,
 * reconnect and invalidation refetched it (reliant-web 974daf96 and 538c6a04,
 * 2026-12-17..22).
 *
 * So the call site says so, with optionalRead(options) around its query
 * options. Unimplemented then settles the query: not reported
 * (rpcErrorPolicy.ts), not retried, not refetched. Any other failure of the
 * same read, and Unimplemented from any rpc not marked, reports as before.
 *
 * The answer is kept only as long as the query's cache entry, in memory, so a
 * page load after the server starts serving the rpc reads it.
 */
import { Code, ConnectError, createContextKey, createContextValues } from "@connectrpc/connect";
import type { ServiceQueryInput } from "@reliantlabs/forge-web-runtime/service-hooks";

import { shouldRetryQuery } from "@/lib/queryRetry";

/** Set on a call whose caller treats Unimplemented as "absent"; see optionalRead. */
export const optionalReadKey = createContextKey(false, {
  description: "the caller can do without this read: Unimplemented is an answer",
});

function isUnimplemented(error: unknown): boolean {
  return error instanceof ConnectError && error.code === Code.Unimplemented;
}

/** A generated read's options, for a read the server may not implement. */
export function optionalRead<Response, TData = Response>(
  options: Omit<ServiceQueryInput<Response, TData>, "callOptions" | "retry"> = {},
): ServiceQueryInput<Response, TData> {
  const { enabled } = options;
  return {
    ...options,
    // Disabled is the one state no refetch trigger gets past.
    enabled: (query) =>
      !isUnimplemented(query.state.error) && (typeof enabled === "function" ? enabled(query) : enabled !== false),
    retry: (failureCount, error) => !isUnimplemented(error) && shouldRetryQuery(failureCount, error),
    callOptions: () => ({ contextValues: createContextValues().set(optionalReadKey, true) }),
  };
}
