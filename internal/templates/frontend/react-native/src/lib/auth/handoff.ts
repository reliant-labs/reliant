// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// Native sign-in: the login broker's PKCE sign-in handoff, driven from the app.
// The app never sees a refresh or access token and registers nothing with the
// identity provider. It asks the broker (this app's own API) to start a
// handoff, sends the person to the broker's sign-in and consent pages in the
// SYSTEM browser (RFC 8252: never a webview), and redeems the one-time code
// the browser returns for an opaque `fs_…` bearer session the server keeps
// renewing. The Go reference is forge/pkg/oauth2 HandoffLogin.
//
//   POST /auth/handoff/start   {code_challenge, code_challenge_method: "S256", redirect_uri, state}
//                              → {authorize_url}
//   browser: authorize_url     sign-in (when signed out), then the explicit "Continue"
//   browser → redirect_uri?code=…&state=…
//   POST /auth/handoff/redeem  {code, code_verifier, redirect_uri}
//                              → {kind: "native", session: "fs_…", expires_at}
//
// Everything platform-specific is injected, so the protocol runs in Jest
// against a fake broker (tests/handoff.test.ts) with no device.

export type HandoffErrorCode =
  | "cancelled" // the person closed the browser
  | "denied" // the browser came back with an error
  | "state_mismatch" // the callback is not for this sign-in
  | "invalid" // the broker refused the start or the redeem
  | "reauth_required" // the browser session must sign in again
  | "unavailable"; // the broker could not be reached

export class HandoffError extends Error {
  constructor(
    readonly code: HandoffErrorCode,
    message: string,
  ) {
    super(message);
    this.name = "HandoffError";
  }
}

export interface Pkce {
  verifier: string;
  challenge: string;
}

export interface AuthSessionResult {
  type: "success" | "cancel" | "dismiss" | "locked" | string;
  url?: string;
}

export interface HandoffDeps {
  /** The API origin that serves /auth/handoff/* (no trailing slash needed). */
  apiUrl: string;
  /** Where the browser returns: the app's scheme or its universal link. */
  redirectUri: string;
  fetch: typeof globalThis.fetch;
  /** Opens the system browser on `url` until it returns to `redirectUri`. */
  openAuthSession: (url: string, redirectUri: string) => Promise<AuthSessionResult>;
  newPkce: () => Promise<Pkce>;
  newState: () => Promise<string>;
}

export interface HandoffSession {
  /** The opaque bearer credential: send it as `Authorization: Bearer <session>`. */
  session: string;
  /** When the server ends it, an RFC 3339 time. */
  expiresAt: string;
}

const join = (base: string, path: string) => base.replace(/\/+$/, "") + path;

async function postJSON(
  deps: HandoffDeps,
  path: string,
  body: unknown,
): Promise<{ status: number; body: Record<string, unknown> }> {
  let res: Response;
  try {
    res = await deps.fetch(join(deps.apiUrl, path), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
    });
  } catch {
    throw new HandoffError(
      "unavailable",
      "Could not reach the server. Check your connection and try again.",
    );
  }
  let parsed: Record<string, unknown> = {};
  try {
    parsed = (await res.json()) as Record<string, unknown>;
  } catch {
    // A non-JSON answer is handled by the status below.
  }
  return { status: res.status, body: parsed };
}

/** The `code` and `state` a callback URL carries, or the error it reports. */
export function parseCallback(url: string, redirectUri: string): { code: string; state: string } {
  const hash = url.indexOf("#");
  const clean = hash >= 0 ? url.slice(0, hash) : url;
  const q = clean.indexOf("?");
  const base = q >= 0 ? clean.slice(0, q) : clean;
  // Only a return to THIS app's own redirect is a callback.
  if (base !== redirectUri) {
    throw new HandoffError("state_mismatch", "The sign-in returned to an unexpected address.");
  }
  const params: Record<string, string> = {};
  for (const pair of (q >= 0 ? clean.slice(q + 1) : "").split("&")) {
    if (!pair) continue;
    const eq = pair.indexOf("=");
    const key = decodeURIComponent((eq >= 0 ? pair.slice(0, eq) : pair).replace(/\+/g, " "));
    params[key] = eq >= 0 ? decodeURIComponent(pair.slice(eq + 1).replace(/\+/g, " ")) : "";
  }
  if (params.error) {
    throw new HandoffError("denied", "Sign-in was not completed.");
  }
  return { code: params.code ?? "", state: params.state ?? "" };
}

/**
 * Runs one sign-in. Resolves with the new bearer session; rejects with a
 * HandoffError whose `code` says what the UI should do.
 */
export async function signInWithHandoff(deps: HandoffDeps): Promise<HandoffSession> {
  const pkce = await deps.newPkce();
  const state = await deps.newState();

  const start = await postJSON(deps, "/auth/handoff/start", {
    code_challenge: pkce.challenge,
    code_challenge_method: "S256",
    redirect_uri: deps.redirectUri,
    state,
  });
  const authorizeUrl = start.body.authorize_url;
  if (start.status !== 200 || typeof authorizeUrl !== "string" || authorizeUrl === "") {
    throw new HandoffError(
      start.status >= 500 ? "unavailable" : "invalid",
      start.status === 400
        ? "This app is not allowed to sign in here. Declare it as a forge.ClientApp and run forge env up again."
        : "Sign-in is unavailable right now.",
    );
  }

  const result = await deps.openAuthSession(authorizeUrl, deps.redirectUri);
  if (result.type !== "success" || !result.url) {
    throw new HandoffError("cancelled", "Sign-in was cancelled.");
  }
  const { code, state: returned } = parseCallback(result.url, deps.redirectUri);
  // Constant-time comparison is not needed: state is not a secret the
  // attacker can learn bit by bit, only a value that must match.
  if (returned !== state || code === "") {
    throw new HandoffError("state_mismatch", "The sign-in did not match this request. Try again.");
  }

  const redeem = await postJSON(deps, "/auth/handoff/redeem", {
    code,
    code_verifier: pkce.verifier,
    redirect_uri: deps.redirectUri,
  });
  const session = redeem.body.session;
  if (
    redeem.status !== 200 ||
    redeem.body.kind !== "native" ||
    typeof session !== "string" ||
    !session.startsWith("fs_")
  ) {
    throw new HandoffError(
      redeem.body.code === "reauth_required"
        ? "reauth_required"
        : redeem.status >= 500
          ? "unavailable"
          : "invalid",
      "Sign-in could not be completed. Try again.",
    );
  }
  return {
    session,
    expiresAt: typeof redeem.body.expires_at === "string" ? redeem.body.expires_at : "",
  };
}

/**
 * Ends the server session. Best effort: the caller wipes its own copy
 * whether or not the server could be reached, and a session the server
 * still holds expires on its own.
 */
export async function signOutOfBroker(
  apiUrl: string,
  session: string,
  fetchImpl: typeof globalThis.fetch,
): Promise<boolean> {
  try {
    const res = await fetchImpl(join(apiUrl, "/auth/logout"), {
      method: "POST",
      headers: { Authorization: `Bearer ${session}`, "Content-Type": "application/json" },
      body: "{}",
    });
    return res.ok;
  } catch {
    return false;
  }
}

export interface SessionIdentity {
  authenticated: boolean;
  email?: string;
  name?: string;
  subject?: string;
}

/**
 * Who the server says a session belongs to (presentation only). `null`: the
 * server says there is no such session (it ended, was revoked, or expired), so
 * the caller drops its copy. `undefined`: the server could not be asked, which
 * says nothing about the session, so the caller keeps it.
 */
export async function fetchSessionIdentity(
  apiUrl: string,
  session: string,
  fetchImpl: typeof globalThis.fetch,
): Promise<SessionIdentity | null | undefined> {
  let res: Response;
  try {
    res = await fetchImpl(join(apiUrl, "/auth/session"), {
      headers: { Authorization: `Bearer ${session}` },
    });
  } catch {
    return undefined;
  }
  if (res.status >= 500) return undefined;
  if (!res.ok) return null;
  try {
    const body = (await res.json()) as SessionIdentity;
    return body.authenticated ? body : null;
  } catch {
    return undefined;
  }
}
