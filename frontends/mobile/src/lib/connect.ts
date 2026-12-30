import { createConnectTransport } from "@connectrpc/connect-web";
import { Code, ConnectError, createClient, type Transport } from "@connectrpc/connect";
import { fetch as expoFetch } from "expo/fetch";
import { buildRuntimeInterceptors } from "@reliantlabs/forge-web-runtime/interceptors";
import type { DescService } from "@bufbuild/protobuf";
import { Platform } from "react-native";
import { DEV_API_URL } from "./apiurl_gen";
import { CLOUD_API, CLOUD_PREVIEW } from "./auth/cloud";
import { PERSON_MODE } from "./auth/person";
import { getIdentityEpoch, getSessionToken } from "./auth/session-token";
import { emitAuthExpired } from "./events";

// The API URL is read from the EXPO_PUBLIC_API_URL environment variable.
// In dev it falls back to DEV_API_URL — regenerated on every `forge
// generate` (src/lib/apiurl_gen.ts) so it tracks the port the backend
// actually binds. In a deployable build the per-env EXPO_PUBLIC_API_URL is
// injected from KCL (forge.Frontend config / env_vars); this floor is
// dev-only.
//
// No same-origin dev proxy here, unlike the web scaffolds' `/_api`
// (src/lib/api-base.ts in a Next.js or Vite frontend). A native app has no
// page origin to proxy through: on a device or emulator "localhost" is the
// device itself, so point EXPO_PUBLIC_API_URL at an address the device can
// reach (the dev machine's LAN IP, or a tunnel to the API port).
// forge:lint-disable-next-line forgeconv-frontend-process-env: The installed native binary is intentionally bound to its stage; Metro supplies the live URL in dev.
const baseUrl = process.env.EXPO_PUBLIC_API_URL ?? DEV_API_URL;

// The origin native sign-in talks to (the broker's /auth/* routes live on the
// API) and keys the stored session by.
export const apiBaseUrl = baseUrl;

// The bearer session the transport presents, read per call from
// src/lib/auth/session-token (src/lib/auth/context.tsx sets it after sign-in
// and clears it at sign-out), so a sign-in or sign-out takes effect on the
// next request with nothing to invalidate. It is an opaque `fs_…` local
// session or an `rlat_…` read-only preview bearer, never an IdP credential.
let _getToken: () => Promise<string | null> = async () => getSessionToken();

export function setAuthTokenGetter(fn: () => Promise<string | null>) {
  _getToken = fn;
}

// Interceptors for ONE service's calls (a header every call of that service
// carries, a scheduler or quota guard in front of it) go in
// buildRuntimeInterceptors' `serviceInterceptors`, keyed by the service's
// fully-qualified proto name (the generated descriptor's `typeName`). Each
// list runs only for that service's RPCs, inside error-normalize, so what it
// throws reaches callers typed. It needs @reliantlabs/forge-web-runtime newer
// than 0.13.21, the first release that exports forService:
//
//   serviceInterceptors: { [ReportService.typeName]: [reportQuotaGuard] },
//
// One call's headers or context values are the call site's instead: the
// generated hooks' `callOptions`, which such an interceptor reads back
// through `req.contextValues`.
//
// The forge frontend runtime owns the interceptor stack: auth-token attach,
// brand headers, W3C traceparent propagation (so backend spans join the same
// trace — always on, no collector required) and typed error normalization.
// It is the SAME stack the Next.js and Vite SPA frontends build, so a mobile
// request is as traceable as a browser one. The token getter resolves the
// CURRENT token on every call, so wiring it after login is enough — there is
// no captured value to go stale.
//
// The import is the runtime's DOM-free entry point, not its "." barrel: the
// barrel also carries browser UI components that native transport does not
// need. "/interceptors" reaches only the transport layer.
//
// A request the server refuses as Unauthenticated (HTTP 401) emits
// `auth:expired`: the auth context re-asks who is signed in and drops a
// session the server no longer knows, so a revoked or expired session returns
// the person to sign-in instead of leaving every screen on an error.
const interceptors = buildRuntimeInterceptors({
  // The release handshake reloads browser tabs, not installed apps. Expo's
  // native Babel transform lowers its `yield*` over Connect's response
  // iterator (which has no `throw()`), masking a rejected read with a TypeError.
  release: Platform.OS === "web" ? undefined : false,
  getToken: () => _getToken(),
  onError: (err) => {
    if (err.code === Code.Unauthenticated) emitAuthExpired();
  },
});

// Hermes' built-in fetch (React Native's XHR-backed polyfill) buffers the whole
// response, so a server-streaming RPC would deliver nothing until the stream
// ends. expo/fetch is Expo's native fetch: its Response.body is a real
// ReadableStream fed chunk by chunk from the platform networking stack, which
// is what connect-web's streaming path reads. It is passed explicitly, rather
// than relying on the global, so streaming does not depend on
// EXPO_PUBLIC_USE_RN_FETCH (which swaps the global back to React Native's).
// On web, expo/fetch resolves to the browser's own fetch.
//
// Unary calls go through it too, so every call has one network layer and the
// same AbortSignal semantics: aborting cancels the native request and errors
// the body stream.
//
// createTransport takes the fetch implementation as a parameter only so tests
// can drive the real transport with a fake network; the app uses `transport`
// below, which always gets expo/fetch.
export function createTransport(
  fetchImpl: typeof globalThis.fetch = expoFetch,
  sessionIsCurrent?: () => boolean,
): Transport {
  return createConnectTransport({
    baseUrl,
    interceptors,
    fetch:
      sessionIsCurrent || CLOUD_PREVIEW || PERSON_MODE
        ? (input, init) => {
            // Also checked after the async auth interceptor resolves, before bytes
            // leave this device. An old chat's SDK retry cannot use a new account.
            if (sessionIsCurrent && !sessionIsCurrent())
              throw new ConnectError("Session changed", Code.Canceled);
            if (!CLOUD_PREVIEW && !PERSON_MODE) return fetchImpl(input, init);
            if (baseUrl.replace(/\/+$/, "") !== CLOUD_API) {
              throw new ConnectError("Invalid Reliant Cloud API origin", Code.FailedPrecondition);
            }
            return fetchImpl(input, { ...init, credentials: "omit", redirect: "error" });
          }
        : fetchImpl,
  });
}

export const transport = createTransport();

export function transportForIdentity(epoch = getIdentityEpoch()): Transport {
  return createTransport(undefined, () => getIdentityEpoch() === epoch);
}

/**
 * connectClient creates a typed Connect client for a given service descriptor.
 *
 * Usage:
 *   import { UserService } from "../gen/user/v1/user_pb";
 *
 *   const client = connectClient(UserService);
 *   const user = await client.getUser({ id: "1" });
 */
export function connectClient<S extends DescService>(service: S, callTransport = transport) {
  return createClient(service, callTransport);
}
