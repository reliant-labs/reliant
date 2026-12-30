import { loadConfig } from "@/lib/config_gen";

import type { AuthProvider, AuthUser } from "./provider";

/**
 * The scaffolded {@link AuthProvider} — a session with no credential behind
 * it. It has exactly two states, and which one it is in is decided by what
 * it was actually given, never by a "pretend I'm logged in" switch:
 *
 *  1. **Mock mode.** Every RPC is answered locally, so there is no server to
 *     authenticate to. The session is a FIXTURE — it exists so scaffolded UI
 *     has a user to render — and `logout()` moves it for real, so a
 *     signed-out state can be built against.
 *
 *  2. **A real backend.** Signed out, no credential, and a warning on first
 *     use: this bundle is driving a real server with nothing to present, so
 *     anything gated on identity will 401. That is the honest state, not a
 *     bug — forge issues no tokens, so it ships no session.
 *
 * There is no persistence and no real token in this file. A fixture session
 * restored across a reload would still be a fixture, and a real credential
 * inlined into a bundle would be a credential in the repo.
 *
 * ── Wiring real sign-in (this is the file to replace) ─────────────────
 * React Native is the one tree that still needs a provider: it has no
 * automatic cookie jar and no same-origin, so it cannot use the browser
 * frontends' native sign-in and must carry its own credential. Implement
 * {@link AuthProvider} over your IdP's native SDK — or over a token your
 * app obtains and stores itself — and use it in `src/lib/auth/context.tsx`
 * in place of this one. Feed the same object's `getToken` to the transport
 * in `app/_layout.tsx` (`setAuthTokenGetter`), so the UI and the requests
 * cannot disagree about who is signed in. Point the backend's
 * `jwt_jwks_url` at the same issuer and both halves agree.
 */
// Read through the generated typed config, the same source the rest of the
// frontend reads. Reading a build-time-inlined NEXT_PUBLIC_/VITE_ name here
// instead would split the decision across two sources: the app would be in
// mock mode while this file, seeing an env var the typed-config build never
// sets, believed it was driving a real backend — so the "mock" provider
// returned a null user and a null token, and scaffolded UI rendered signed
// out.
//
// Deliberately a function, not a module-scope const: loadConfig() throws on
// invalid config, and evaluating that at import time turns a fixable
// misconfiguration into a blank page with a stack trace pointing at an import.
function mockMode(): string | undefined {
  return loadConfig().MOCK_API || undefined;
}

// "true"   — pure mock: every RPC is answered locally, so the fixture token
//            is never shown to a server.
// "hybrid" — scenario handlers overlay a real backend and unmatched RPCs are
//            forwarded. Those DO need a credential this provider does not
//            have, so the fixture session renders but nothing is sent.
const isPureMock = () => mockMode() === "true";

/**
 * Whether this bundle runs in a mock mode ("true" or "hybrid") — the modes in
 * which the signed-in user is the fixture below rather than whoever the
 * server says. `src/lib/auth/context.tsx` asks this before it asks the server.
 */
export function isMockMode(): boolean {
  return isPureMock() || mockMode() === "hybrid";
}

// A stand-in session for mock mode, where nothing reaches the network. It is
// not a credential and no server accepts it — it exists so scaffolded UI has
// a user to render while the mock transport answers.
const MOCK_USER: AuthUser = {
  id: "mock-user-1",
  email: "dev@localhost",
  name: "Dev User",
};
const MOCK_TOKEN = "mock-token-dev";

export function createSessionAuthProvider(): AuthProvider {
  // The session this provider can offer at all. Null against a real backend.
  const fixtureUser: AuthUser | null = isMockMode() ? MOCK_USER : null;

  // Starts signed in when there is something to be signed in WITH. The value
  // is inlined into the bundle at build time, so a server render and the
  // first client render agree and there is no hydration mismatch.
  let current: AuthUser | null = fixtureUser;

  // Warn on first use, not at construction: a tree may build this as a
  // fallback even when the app wires a real provider, so an eager warning
  // would fire at apps that did the right thing.
  let warned = false;
  const warnUnwired = () => {
    if (fixtureUser || warned) return;
    warned = true;
    console.warn(
      "[auth] No credential: this bundle is driving a real backend with nothing to present, " +
        "so every request that needs identity will 401. Implement AuthProvider over your IdP " +
        "and use it in src/lib/auth/context.tsx.",
    );
  };

  return {
    // Only pure mock hands out the fixture token, and only the mock transport
    // ever sees it. In hybrid mode a forwarded request goes out with no
    // Authorization header rather than one no server would accept.
    getToken: async () => {
      warnUnwired();
      return current && isPureMock() ? MOCK_TOKEN : null;
    },
    getUser: () => {
      warnUnwired();
      return current;
    },
    logout: async () => {
      current = null;
    },
  };
}
