/**
 * Pluggable auth-token source for the Connect interceptor chain.
 *
 * Why this exists
 * ---------------
 * `authInterceptor` and `unauthInterceptor` in `transport.ts` used to read
 * `localStorage` and call `supabase.auth.getSession()` directly. That hard-wires
 * two browser-only assumptions into the transport layer, which blocks three
 * things we want:
 *
 *   1. **Mobile web (`/m/*`)** — same browser APIs, so this is a no-op today,
 *      but it's the seam the other two need and it's cheapest to add now.
 *   2. **A native shell (React Native / Expo)** — no `localStorage`, no DOM;
 *      tokens live in Keychain / SecureStore behind an async API.
 *   3. **An embeddable, white-labeled chat/workflow widget** — the host app owns
 *      auth entirely and must be able to hand us a token getter. A module-global
 *      `localStorage` read is not something an embedder can override.
 *
 * The contract is deliberately two methods, not one. `unauthInterceptor` needs
 * to answer "is there a session at all?" *without* forcing a token refresh —
 * it only auto-signs-out when a 401 arrives while a session is believed active,
 * and using `getToken()` for that would trigger a refresh on every 401.
 *
 * Default behavior is byte-for-byte the previous inline logic (API key first,
 * then Supabase), so nothing changes for web/Electron until a caller opts in.
 */

import { logger } from "../lib/logger";
import { isForgeAuth } from "../lib/auth/forge-api";

/** Where the transport gets bearer tokens and session-liveness answers. */
export interface AuthTokenProvider {
  /**
   * Bearer token for the `Authorization` header, or null when unauthenticated.
   * May refresh under the hood; called on every outbound RPC, so
   * implementations should cache.
   */
  getToken(): Promise<string | null>;

  /**
   * Whether a session is *believed* active, used to decide if a 401 should
   * trigger auto-sign-out. Must NOT trigger a token refresh — a 401 storm
   * would otherwise stampede the refresh endpoint.
   */
  hasSession(): Promise<boolean>;

  /**
   * Exchange the session for a fresh access token after the backend rejected
   * the current one. Returns the new token, or null when the session cannot
   * be refreshed (a long-lived API key, a revoked refresh token, no session).
   * Called at most once per burst of rejections — see `unauthInterceptor`.
   */
  refresh(): Promise<string | null>;

  /**
   * Whether the credential is a long-lived API key rather than a session.
   * A key cannot be refreshed, so a 401 signs it out only once the reliant
   * api-server, asked directly, rejects the key itself; a person-only RPC
   * refusing a valid key does not (transport.ts probeCredential).
   * Optional: a provider without it is treated as a session.
   */
  isApiKey?(): boolean;
}

/** Key under which `ApiKeyLogin` stores a long-lived API key. */
const API_KEY_STORAGE_KEY = "reliant-api-key";

function readApiKey(): string | null {
  // `typeof` guard: this module is imported by `grpc-unauth.ts`, which runs in
  // contexts (SSR, tests, RN) where `localStorage` is absent.
  if (typeof localStorage === "undefined") return null;
  try {
    return localStorage.getItem(API_KEY_STORAGE_KEY);
  } catch {
    // Safari in Private Browsing throws on localStorage access rather than
    // returning null. Treat as "no API key" and fall through to Supabase.
    return null;
  }
}

/**
 * Browser/Electron provider: API key first, then the Supabase session.
 *
 * Supabase is imported lazily to preserve the existing cycle-break — a static
 * import would create `supabase → devAuth (grpc-unauth) → transport → supabase`.
 */
export const browserAuthTokenProvider: AuthTokenProvider = {
  async getToken() {
    const apiKey = readApiKey();
    if (apiKey) return apiKey;

    try {
      const { supabase } = await import("../lib/supabase");
      const {
        data: { session },
      } = await supabase.auth.getSession();
      return session?.access_token ?? null;
    } catch (error) {
      logger.error("[auth] Error getting session in interceptor:", {
        error: error instanceof Error ? error.message : String(error),
      });
      return null;
    }
  },

  async hasSession() {
    if (readApiKey()) return true;
    try {
      const { supabase } = await import("../lib/supabase");
      const {
        data: { session },
      } = await supabase.auth.getSession();
      return !!session?.access_token;
    } catch {
      // Fall through as "no session"; nothing to clear.
      return false;
    }
  },

  isApiKey() {
    return !!readApiKey();
  },

  async refresh() {
    // An API key is not a session: there is nothing to refresh it with, and a
    // rejected key stays rejected.
    if (readApiKey()) return null;
    try {
      const { supabase } = await import("../lib/supabase");
      const { data, error } = await supabase.auth.refreshSession();
      if (error) return null;
      return data.session?.access_token ?? null;
    } catch {
      return null;
    }
  },
};

/**
 * forge mode (AUTH_PROVIDER "forge", lib/auth/forge-api.ts): the session is
 * the login broker's HttpOnly cookie, sent by the browser on every
 * same-origin request (`credentials: "include"`), so there is no bearer to
 * attach. An API key (self-host `apikey` mode) is still a bearer.
 *
 * `refresh()` never produces a token: the broker refreshes the tokens it holds
 * server-side. A 401 in this mode is judged by asking the broker whether the
 * cookie still names a session (transport.ts cookie recovery), never by
 * swapping credentials.
 */
export const cookieSessionTokenProvider: AuthTokenProvider = {
  async getToken() {
    return readApiKey();
  },

  async hasSession() {
    if (readApiKey()) return true;
    const { useAuthStore } = await import("../store/authStore");
    return useAuthStore.getState().identity !== null;
  },

  isApiKey() {
    return !!readApiKey();
  },

  async refresh() {
    return null;
  },
};

/** The browser default for this page's sign-in provider. */
function defaultProvider(): AuthTokenProvider {
  return isForgeAuth() ? cookieSessionTokenProvider : browserAuthTokenProvider;
}

// Module-level rather than React context on purpose: interceptors are built at
// transport-construction time, which happens outside React (and before the
// first render) in `lib/connect.ts`. A context would invert that lifecycle.
// `ReliantProvider` sets this during its initialization effect. Null: the
// browser default for the configured provider, decided per request so a
// config.js that loads after this module still decides it.
let _provider: AuthTokenProvider | null = null;

/**
 * Swap the token source. Call once during app/embed bootstrap, before the
 * first RPC. Passing null restores the browser default.
 */
export function setAuthTokenProvider(provider: AuthTokenProvider | null): void {
  _provider = provider;
}

/** Current token source. Interceptors call this per-request. */
export function getAuthTokenProvider(): AuthTokenProvider {
  return _provider ?? defaultProvider();
}
