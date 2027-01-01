import { HandoffError, type HandoffDeps, type SessionIdentity } from "./handoff";

// forge:lint-disable-next-line forgeconv-frontend-process-env: Preview auth is an explicit native build opt-in; it never follows a configurable issuer.
export const CLOUD_PREVIEW = process.env.EXPO_PUBLIC_RELIANT_CLOUD_AUTH === "true";
// Test only: a Debug bundle may stand a server on this machine in for production.
// A release bundle has __DEV__ false, so the variable is never read there.
// forge:lint-disable-next-line forgeconv-frontend-process-env: Build-time test switch; it accepts a loopback origin only.
const TEST_ORIGIN = __DEV__ ? process.env.EXPO_PUBLIC_RELIANT_TEST_LOOPBACK : undefined;
export const LOOPBACK =
  TEST_ORIGIN && /^http:\/\/127\.0\.0\.1:[0-9]{1,5}$/.test(TEST_ORIGIN) ? TEST_ORIGIN : undefined;
export const CLOUD_API = LOOPBACK ?? "https://api.reliantapi.com";
export const CLOUD_ISSUER = LOOPBACK ?? "https://admin.reliantapi.com";
export const MOBILE_REDIRECT = "com.reliant.mobile:/auth/oauth/callback";
export const MOBILE_SCOPE = "reliant:mobile:read";
const MOBILE_CLIENT = "reliant-mobile";
const MAX_TTL_SECONDS = 86_400;

export interface CloudSession {
  session: string;
  expiresAt: string;
  orgId: string;
}

export function isCloudBearer(value: unknown): value is string {
  return typeof value === "string" && /^rlat_[0-9A-Za-z]{32}$/.test(value);
}

const form = (values: Record<string, string>) =>
  Object.entries(values)
    .map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(v)}`)
    .join("&");

function callbackCode(url: string, state: string): string {
  const bad = () =>
    new HandoffError("state_mismatch", "The sign-in did not match this request. Try again.");
  if (!url.startsWith(`${MOBILE_REDIRECT}?`) || url.includes("#")) throw bad();
  const values = new Map<string, string>();
  try {
    for (const part of url.slice(MOBILE_REDIRECT.length + 1).split("&")) {
      const eq = part.indexOf("=");
      if (eq < 0) continue;
      const key = decodeURIComponent(part.slice(0, eq).replace(/\+/g, " "));
      if (values.has(key)) throw bad();
      values.set(key, decodeURIComponent(part.slice(eq + 1).replace(/\+/g, " ")));
    }
  } catch {
    throw bad();
  }
  if (values.get("state") !== state) throw bad();
  const code = values.get("code");
  if (values.has("error")) {
    if (values.has("code")) throw bad();
    throw new HandoffError("denied", "Sign-in was not completed.");
  }
  if (!code) throw bad();
  return code;
}

type CloudDeps = Pick<HandoffDeps, "fetch" | "newPkce" | "newState" | "openAuthSession"> & {
  now?: () => number;
};

// A hung authority must not trap the app at boot or leave sign-in spinning.
async function withDeadline<T>(run: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), 10_000);
  try {
    return await run(controller.signal);
  } finally {
    clearTimeout(timer);
  }
}

// Only the authorization request enters the system browser. The token and
// lifecycle calls go directly to the pinned issuer, without browser cookies.
export async function signInWithCloud(deps: CloudDeps): Promise<CloudSession> {
  const { verifier, challenge } = await deps.newPkce();
  const state = await deps.newState();
  const binding = { client_id: MOBILE_CLIENT, redirect_uri: MOBILE_REDIRECT };
  const query = form({
    ...binding,
    response_type: "code",
    code_challenge_method: "S256",
    code_challenge: challenge,
    state,
    scope: MOBILE_SCOPE,
  });
  const result = await deps.openAuthSession(
    `${CLOUD_ISSUER}/oauth/authorize?${query}`,
    MOBILE_REDIRECT,
  );
  if (result.type !== "success" || !result.url)
    throw new HandoffError("cancelled", "Sign-in was cancelled.");
  const code = callbackCode(result.url, state);
  const started = (deps.now ?? Date.now)();
  try {
    return await withDeadline(async (signal) => {
      const reply = await deps.fetch(`${CLOUD_ISSUER}/oauth/token`, {
        credentials: "omit",
        redirect: "error",
        method: "POST",
        signal,
        headers: { "Content-Type": "application/x-www-form-urlencoded" },
        body: form({ ...binding, grant_type: "authorization_code", code, code_verifier: verifier }),
      });
      const body = !reply.redirected && reply.ok ? await reply.json().catch(() => null) : null;
      const ttl = body?.expires_in;
      if (
        !isCloudBearer(body?.access_token) ||
        body.token_type !== "Bearer" ||
        body.scope !== MOBILE_SCOPE ||
        body.all_scopes ||
        typeof body.org_id !== "string" ||
        !body.org_id.trim() ||
        !Number.isInteger(ttl) ||
        ttl <= 0 ||
        ttl > MAX_TTL_SECONDS
      ) {
        throw new HandoffError(
          reply.status >= 500 ? "unavailable" : "invalid",
          "Sign-in could not be completed. Try again.",
        );
      }
      return {
        session: body.access_token,
        expiresAt: new Date(started + ttl * 1000).toISOString(),
        orgId: body.org_id,
      };
    });
  } catch (err) {
    if (err instanceof HandoffError) throw err;
    throw new HandoffError("unavailable", "Could not reach Reliant sign-in. Try again.");
  }
}

const bearer = (session: string) => ({
  credentials: "omit" as const,
  redirect: "error" as const,
  headers: { Authorization: `Bearer ${session}` },
});

/** null means invalid/ended, undefined means no authoritative response. */
export async function fetchCloudIdentity(
  session: CloudSession,
  fetchImpl: typeof globalThis.fetch,
  now = Date.now,
): Promise<(SessionIdentity & { orgId: string; readOnly: true }) | null | undefined> {
  const expired = () => !(Date.parse(session.expiresAt) > now());
  if (expired() || !isCloudBearer(session.session)) return null;
  try {
    return await withDeadline(async (signal) => {
      const res = await fetchImpl(`${CLOUD_ISSUER}/oauth/mobile/session`, {
        ...bearer(session.session),
        signal,
      });
      if (res.redirected) return undefined;
      if (res.status === 401 || expired()) return null;
      if (!res.ok) return undefined;
      const data = await res.json();
      if (expired()) return null;
      if (
        typeof data?.subject !== "string" ||
        !data.subject.trim() ||
        typeof data.org_id !== "string"
      )
        return undefined;
      if (data.org_id !== session.orgId) return null;
      return {
        authenticated: true,
        subject: data.subject,
        orgId: data.org_id,
        readOnly: true,
        email: typeof data.email === "string" ? data.email : undefined,
      };
    });
  } catch {
    return expired() ? null : undefined;
  }
}

/** An offline sign-out still forgets the local copy; the grant expires on its own. */
export async function revokeCloudSession(
  session: string,
  fetchImpl: typeof globalThis.fetch,
): Promise<void> {
  if (!isCloudBearer(session)) return;
  try {
    await withDeadline((signal) =>
      fetchImpl(`${CLOUD_ISSUER}/oauth/mobile/revoke`, {
        ...bearer(session),
        method: "POST",
        signal,
      }),
    );
  } catch {
    // Best effort; does not sign out the system browser.
  }
}
