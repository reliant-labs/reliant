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
    url.protocol !== "https:" ||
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

function parseCallback(url: string): string {
  if (!url.startsWith(`${PERSON_REDIRECT}?`) || url.includes("#"))
    throw new HandoffError("invalid", "Invalid sign-in callback.");
  const params = new URLSearchParams(url.slice(PERSON_REDIRECT.length + 1));
  // Never accept tokens in a redirect or ambiguous duplicate parameters.
  const keys = Array.from(params.keys());
  if (new Set(keys).size !== keys.length || keys.some((k) => k !== "code") || !params.get("code"))
    throw new HandoffError("invalid", "Invalid sign-in callback.");
  return params.get("code")!;
}

type Deps = Pick<HandoffDeps, "fetch" | "newPkce" | "openAuthSession">;
const headers = (key: string) => ({ apikey: key, "Content-Type": "application/json" });
async function request(
  fetchImpl: typeof globalThis.fetch,
  url: string,
  init: RequestInit,
): Promise<Response> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 10_000);
  try {
    return await fetchImpl(url, {
      ...init,
      signal: controller.signal,
      credentials: "omit",
      redirect: "error",
    });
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

export async function signInPerson(config: PersonConfig, deps: Deps): Promise<PersonSession> {
  const { verifier, challenge } = await deps.newPkce();
  const query = new URLSearchParams({
    provider: "google",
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
  const res = await request(deps.fetch, `${config.issuer}/auth/v1/token?grant_type=pkce`, {
    method: "POST",
    headers: headers(config.key),
    body: JSON.stringify({ auth_code: code, code_verifier: verifier }),
  });
  if (!res.ok || res.redirected)
    throw new HandoffError("invalid", "Sign-in could not be completed.");
  return sessionFrom(await res.json(), started);
}

// null: revoked; undefined: temporarily unavailable. Retain refresh credentials on network failure.
export async function refreshPerson(
  config: PersonConfig,
  session: PersonSession,
  fetchImpl: typeof globalThis.fetch,
): Promise<PersonSession | null | undefined> {
  try {
    const started = Date.now();
    const res = await request(
      fetchImpl,
      `${config.issuer}/auth/v1/token?grant_type=refresh_token`,
      {
        method: "POST",
        headers: headers(config.key),
        body: JSON.stringify({ refresh_token: session.refreshToken }),
      },
    );
    if (res.status === 400 || res.status === 401) return null;
    if (!res.ok || res.redirected) return undefined;
    return sessionFrom(await res.json(), started);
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
    const res = await request(fetchImpl, `${config.issuer}/auth/v1/user`, {
      headers: { apikey: config.key, Authorization: `Bearer ${session.accessToken}` },
    });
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
    await request(fetchImpl, `${config.issuer}/auth/v1/logout?scope=local`, {
      method: "POST",
      headers: { apikey: config.key, Authorization: `Bearer ${session.accessToken}` },
    });
  } catch {
    /* Local logout still succeeds. */
  }
}
