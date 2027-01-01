import type { AppleCredential } from "./apple";
import { LOOPBACK } from "./cloud";
import { HandoffError, type HandoffDeps } from "./handoff";

// Supabase's dashboard requires an authority in this custom-scheme URL.
// The read-only broker keeps its separately registered single-slash callback.
export const PERSON_REDIRECT = "com.reliant.mobile://auth/oauth/callback";

// This mode is deliberately independent of the read-only OAuth preview.
// forge:lint-disable-next-line forgeconv-frontend-process-env: This is an explicit native build selection.
export const PERSON_MODE = process.env.EXPO_PUBLIC_RELIANT_PERSON_AUTH === "true";
// forge:lint-disable-next-line forgeconv-frontend-process-env: Public project configuration is bound at build time.
const ISSUER = process.env.EXPO_PUBLIC_SUPABASE_URL ?? "";
// forge:lint-disable-next-line forgeconv-frontend-process-env: This is a publishable client key, never a service credential.
const KEY = process.env.EXPO_PUBLIC_SUPABASE_PUBLISHABLE_KEY ?? "";

export interface PersonSession {
  accessToken: string;
  refreshToken: string;
  expiresAt: number;
}
export interface PersonIdentity {
  authenticated: true;
  subject: string;
  email?: string;
}
export interface PersonConfig {
  issuer: string;
  key: string;
}

export function personConfig(): PersonConfig {
  let url: URL;
  try {
    url = new URL(ISSUER);
  } catch {
    throw new HandoffError("invalid", "Configure the public Supabase issuer and publishable key.");
  }
  if (
    // A loopback test build signs in there and nowhere else, so it never holds a real token.
    (LOOPBACK ? url.origin !== LOOPBACK : url.protocol !== "https:") ||
    url.username ||
    url.password ||
    url.search ||
    url.hash ||
    url.pathname !== "/" ||
    !KEY.startsWith("sb_publishable_")
  )
    throw new HandoffError("invalid", "Configure an HTTPS Supabase origin and publishable key.");
  return { issuer: url.origin, key: KEY };
}

function parseCallback(raw: string): string {
  let callback: URL;
  try {
    callback = new URL(raw);
  } catch {
    throw new HandoffError("invalid", "Sign-in returned an unreadable URL. Try again.");
  }
  if (
    callback.protocol !== "com.reliant.mobile:" ||
    callback.hostname !== "auth" ||
    callback.pathname !== "/oauth/callback" ||
    callback.port ||
    callback.username ||
    callback.password
  ) {
    throw new HandoffError("invalid", "Sign-in returned to an unexpected address. Try again.");
  }
  const fragment = new URLSearchParams(callback.hash.slice(1));
  const params = callback.searchParams;
  if (!params.has("code") && (params.has("error") || fragment.has("error"))) {
    if ([params, fragment].some((p) => p.get("error") === "access_denied" && !p.has("error_code")))
      throw new HandoffError("cancelled", "Sign-in was cancelled.");
    throw new HandoffError("denied", "The provider did not complete sign-in. Try another method.");
  }
  // PKCE accepts exactly one code in the query. Some browser/provider versions
  // append an empty fragment or Supabase's empty `sb` marker; neither is data.
  const code = params.get("code");
  const keys = Array.from(params.keys());
  if (
    !code?.trim() ||
    keys.length !== 1 ||
    keys[0] !== "code" ||
    !["", "#sb", "#sb="].includes(callback.hash)
  ) {
    throw new HandoffError(
      "invalid",
      "Sign-in didn’t return a valid authorization code. Try another method.",
    );
  }
  return code;
}

type Deps = Pick<HandoffDeps, "fetch" | "newPkce" | "openAuthSession"> & {
  /** Shows the native Apple sheet; absent where the platform has none. */
  appleCredential?: () => Promise<AppleCredential>;
};
export type PersonSignInMethod =
  | { kind: "apple" }
  | { kind: "oauth"; provider: "google" | "github" }
  | { kind: "password"; email: string; password: string };
const headers = (key: string) => ({ apikey: key, "Content-Type": "application/json" });
async function request<T>(
  fetchImpl: typeof globalThis.fetch,
  url: string,
  init: RequestInit,
  consume: (response: Response) => Promise<T>,
): Promise<T> {
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      // Settle even if the native response body does not honor abort.
      reject(new Error("Request timed out"));
      controller.abort();
    }, 10_000);
  });
  try {
    return await Promise.race([
      fetchImpl(url, {
        ...init,
        signal: controller.signal,
        credentials: "omit",
        redirect: "error",
      }).then(consume),
      timeout,
    ]);
  } finally {
    clearTimeout(timer);
  }
}
function sessionFrom(body: any, now: number): PersonSession {
  if (
    typeof body?.access_token !== "string" ||
    !body.access_token ||
    typeof body.refresh_token !== "string" ||
    !body.refresh_token ||
    !Number.isFinite(body.expires_in) ||
    body.expires_in <= 0 ||
    body.expires_in > 86400
  )
    throw new HandoffError("invalid", "Invalid sign-in response.");
  return {
    accessToken: body.access_token,
    refreshToken: body.refresh_token,
    expiresAt: now + body.expires_in * 1000,
  };
}

export async function signInPerson(
  config: PersonConfig,
  deps: Deps,
  method: PersonSignInMethod = { kind: "oauth", provider: "google" },
): Promise<PersonSession> {
  if (method.kind === "password") {
    const email = method.email.trim();
    if (!email || !method.password)
      throw new HandoffError("invalid", "Enter your email and password.");
    const started = Date.now();
    return request(
      deps.fetch,
      `${config.issuer}/auth/v1/token?grant_type=password`,
      {
        method: "POST",
        headers: headers(config.key),
        body: JSON.stringify({ email, password: method.password }),
      },
      async (response) => {
        if (response.status === 400 || response.status === 401 || response.status === 422)
          throw new HandoffError("invalid", "Couldn’t sign in with that email and password.");
        if (!response.ok || response.redirected)
          throw new HandoffError("unavailable", "Password sign-in is unavailable. Try again.");
        return sessionFrom(await response.json(), started);
      },
    );
  }
  if (method.kind === "apple") {
    if (!deps.appleCredential)
      throw new HandoffError("unavailable", "Sign in with Apple isn’t available on this device.");
    const { identityToken, nonce } = await deps.appleCredential();
    const started = Date.now();
    return request(
      deps.fetch,
      `${config.issuer}/auth/v1/token?grant_type=id_token`,
      {
        method: "POST",
        headers: headers(config.key),
        body: JSON.stringify({ provider: "apple", id_token: identityToken, nonce }),
      },
      async (response) => {
        if (!response.ok || response.redirected)
          throw new HandoffError(
            "invalid",
            "Sign in with Apple could not be completed. Try again.",
          );
        return sessionFrom(await response.json(), started);
      },
    );
  }
  const { verifier, challenge } = await deps.newPkce();
  const query = new URLSearchParams({
    provider: method.provider,
    redirect_to: PERSON_REDIRECT,
    code_challenge: challenge,
    code_challenge_method: "s256",
  });
  const result = await deps.openAuthSession(
    `${config.issuer}/auth/v1/authorize?${query}`,
    PERSON_REDIRECT,
  );
  if (result.type !== "success" || !result.url)
    throw new HandoffError("cancelled", "Sign-in was cancelled.");
  const code = parseCallback(result.url);
  const started = Date.now();
  return request(
    deps.fetch,
    `${config.issuer}/auth/v1/token?grant_type=pkce`,
    {
      method: "POST",
      headers: headers(config.key),
      body: JSON.stringify({ auth_code: code, code_verifier: verifier }),
    },
    async (res) => {
      if (!res.ok || res.redirected)
        throw new HandoffError("invalid", "Sign-in could not be completed.");
      return sessionFrom(await res.json(), started);
    },
  );
}

// null: revoked; undefined: temporarily unavailable. Retain refresh credentials on network failure.
export async function refreshPerson(
  config: PersonConfig,
  session: PersonSession,
  fetchImpl: typeof globalThis.fetch,
): Promise<PersonSession | null | undefined> {
  try {
    const started = Date.now();
    return await request(
      fetchImpl,
      `${config.issuer}/auth/v1/token?grant_type=refresh_token`,
      {
        method: "POST",
        headers: headers(config.key),
        body: JSON.stringify({ refresh_token: session.refreshToken }),
      },
      async (res) => {
        if (res.status === 400 || res.status === 401) return null;
        if (!res.ok || res.redirected) return undefined;
        return sessionFrom(await res.json(), started);
      },
    );
  } catch {
    return undefined;
  }
}
export async function personIdentity(
  config: PersonConfig,
  session: PersonSession,
  fetchImpl: typeof globalThis.fetch,
): Promise<PersonIdentity | null | undefined> {
  if (session.expiresAt <= Date.now()) return null;
  try {
    return await request<PersonIdentity | null | undefined>(
      fetchImpl,
      `${config.issuer}/auth/v1/user`,
      { headers: { apikey: config.key, Authorization: `Bearer ${session.accessToken}` } },
      async (res) => {
        if (res.status === 401 || res.status === 403) return null;
        if (!res.ok || res.redirected) return undefined;
        const user = await res.json();
        if (typeof user?.id !== "string" || !user.id.trim() || session.expiresAt <= Date.now())
          return undefined;
        return {
          authenticated: true,
          subject: user.id,
          email: typeof user.email === "string" ? user.email : undefined,
        };
      },
    );
  } catch {
    return undefined;
  }
}
export async function revokePerson(
  config: PersonConfig,
  session: PersonSession,
  fetchImpl: typeof globalThis.fetch,
): Promise<void> {
  try {
    await request(
      fetchImpl,
      `${config.issuer}/auth/v1/logout?scope=local`,
      {
        method: "POST",
        headers: { apikey: config.key, Authorization: `Bearer ${session.accessToken}` },
      },
      async () => {},
    );
  } catch {
    /* Local logout still succeeds. */
  }
}
