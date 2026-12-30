// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// The bearer session in the OS keychain / keystore (expo-secure-store), one
// entry per API origin: switching EXPO_PUBLIC_API_URL (a dev machine, a
// staging stack) never presents one server's session to another. The value
// is the opaque `fs_…` credential and when it ends, nothing else — no token
// the identity provider issued ever reaches this device.
import * as SecureStore from "expo-secure-store";
import { isCloudBearer, type CloudSession } from "./cloud";
import type { PersonSession } from "./person";

export interface StoredSession {
  session: string;
  expiresAt: string;
}

/** Keychain keys allow letters, digits, '.', '-' and '_'. */
export function sessionKey(apiUrl: string): string {
  // Fixed-width UTF-16 code units are reversible and use only keychain-safe
  // characters. Never restore the old lossy keys: their origin is ambiguous.
  const normalized = apiUrl.replace(/\/+$/, "");
  let encoded = "";
  for (let i = 0; i < normalized.length; i++) {
    encoded += normalized.charCodeAt(i).toString(16).padStart(4, "0");
  }
  return "forge.session.v2." + encoded;
}

const OPTIONS: SecureStore.SecureStoreOptions = {
  keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
};

export async function loadSession(
  apiUrl: string,
  now: Date = new Date(),
): Promise<StoredSession | null> {
  let raw: string | null;
  try {
    raw = await SecureStore.getItemAsync(sessionKey(apiUrl), OPTIONS);
  } catch {
    return null;
  }
  if (!raw) return null;
  try {
    const v = JSON.parse(raw) as Partial<StoredSession>;
    if (typeof v.session !== "string" || !v.session.startsWith("fs_"))
      throw new Error("not a session");
    if (v.expiresAt && new Date(v.expiresAt).getTime() <= now.getTime()) throw new Error("expired");
    return { session: v.session, expiresAt: v.expiresAt ?? "" };
  } catch {
    // Unreadable or past its end: nothing worth keeping.
    await clearSession(apiUrl);
    return null;
  }
}

export async function saveSession(apiUrl: string, value: StoredSession): Promise<void> {
  await SecureStore.setItemAsync(sessionKey(apiUrl), JSON.stringify(value), OPTIONS);
}

export async function clearSession(apiUrl: string): Promise<void> {
  try {
    await SecureStore.deleteItemAsync(sessionKey(apiUrl), OPTIONS);
  } catch {
    // Already gone, or the keychain is locked: the in-memory copy is wiped by the caller.
  }
}

// Separate storage family: a Forge handoff session can never be loaded as an
// OAuth access token, even if both providers use the same API address.
const cloudKey = (apiUrl: string, issuer: string) =>
  `reliant.mobile.${sessionKey(issuer)}.${sessionKey(apiUrl)}`;

export async function loadCloudSession(
  apiUrl: string,
  issuer: string,
): Promise<CloudSession | null> {
  let raw: string | null;
  try {
    raw = await SecureStore.getItemAsync(cloudKey(apiUrl, issuer), OPTIONS);
  } catch {
    return null;
  }
  if (raw === null) return null;
  try {
    const v = JSON.parse(raw) as Partial<CloudSession>;
    if (
      isCloudBearer(v?.session) &&
      typeof v.orgId === "string" &&
      v.orgId.trim() &&
      typeof v.expiresAt === "string" &&
      Date.parse(v.expiresAt) > Date.now()
    )
      return { session: v.session, expiresAt: v.expiresAt, orgId: v.orgId };
  } catch {
    // Invalid JSON is cleared like an expired or unrecognized credential.
  }
  await clearCloudSession(apiUrl, issuer);
  return null;
}

export async function saveCloudSession(
  apiUrl: string,
  issuer: string,
  session: CloudSession,
): Promise<void> {
  await SecureStore.setItemAsync(cloudKey(apiUrl, issuer), JSON.stringify(session), OPTIONS);
}

export async function clearCloudSession(apiUrl: string, issuer: string): Promise<void> {
  try {
    await SecureStore.deleteItemAsync(cloudKey(apiUrl, issuer), OPTIONS);
  } catch {
    // A locked keychain must not prevent clearing in-memory authorization.
  }
}

const personKey = (apiUrl: string, issuer: string) =>
  `reliant.person.${sessionKey(issuer)}.${sessionKey(apiUrl)}`;
// undefined means the Keychain could not be read (e.g. the phone is locked),
// not that the person signed out or the stored entry was missing.
export async function loadPersonSession(
  apiUrl: string,
  issuer: string,
): Promise<PersonSession | null | undefined> {
  let raw: string | null;
  try {
    raw = await SecureStore.getItemAsync(personKey(apiUrl, issuer), OPTIONS);
  } catch {
    return undefined;
  }
  if (!raw) return null;
  try {
    const v = JSON.parse(raw);
    if (
      typeof v.accessToken === "string" &&
      v.accessToken &&
      typeof v.refreshToken === "string" &&
      v.refreshToken &&
      Number.isFinite(v.expiresAt)
    )
      return v;
  } catch {
    /* Invalid stored value. */
  }
  return null;
}
export async function savePersonSession(
  apiUrl: string,
  issuer: string,
  session: PersonSession,
): Promise<void> {
  await SecureStore.setItemAsync(personKey(apiUrl, issuer), JSON.stringify(session), OPTIONS);
}
export async function clearPersonSession(apiUrl: string, issuer: string): Promise<void> {
  try {
    await SecureStore.deleteItemAsync(personKey(apiUrl, issuer), OPTIONS);
  } catch {
    /* Local memory is cleared regardless. */
  }
}
